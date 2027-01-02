# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
cmake_minimum_required(VERSION 3.28)

project(tad-node
  DESCRIPTION "LittleTAD node: answering machine, IVR menus and audio conferences over SIP"
  LANGUAGES C
)

set(CMAKE_C_STANDARD 99)
set(CMAKE_C_EXTENSIONS ON)          # gnu99: the code uses POSIX extensions
set(CMAKE_C_STANDARD_REQUIRED ON)

if(NOT CMAKE_BUILD_TYPE AND NOT CMAKE_CONFIGURATION_TYPES)
  set(CMAKE_BUILD_TYPE RelWithDebInfo CACHE STRING "Build type" FORCE)
endif()

# ---------------------------------------------------------------------------
# pjproject (git submodule, pinned to a release tag)
# ---------------------------------------------------------------------------
set(PJPROJECT_DIR "${CMAKE_CURRENT_SOURCE_DIR}/third_party/pjproject")
if(NOT EXISTS "${PJPROJECT_DIR}/CMakeLists.txt")
  message(FATAL_ERROR
    "pjproject submodule is missing. Run: git submodule update --init")
endif()

# A headless audio server: no C++, no video, no sample apps.
set(PJ_WITH_CXX       OFF CACHE BOOL "" FORCE)
set(PJ_BUILD_APPS     OFF CACHE BOOL "" FORCE)
set(PJMEDIA_WITH_VIDEO OFF CACHE BOOL "" FORCE)
set(BUILD_TESTING     OFF CACHE BOOL "" FORCE)
set(BUILD_SHARED_LIBS OFF CACHE BOOL "" FORCE)

# pjsua sizes its tables at compile time (PJSUA_MAX_CALLS defaults to 4 and
# silently caps max_calls from the config). Applied to pjproject and to us.
set(TAD_MAX_CALLS 256 CACHE STRING "Maximum simultaneous calls (compile-time)")
math(EXPR _tad_media_ports "${TAD_MAX_CALLS} * 4 + 32")   # call, players, tonegen, dtmf
math(EXPR _tad_players     "${TAD_MAX_CALLS} * 2 + 16")
add_compile_definitions(
  PJSUA_MAX_CALLS=${TAD_MAX_CALLS}
  PJSUA_MAX_ACC=64
  PJSUA_MAX_PLAYERS=${_tad_players}
  PJSUA_MAX_RECORDERS=${TAD_MAX_CALLS}
  PJSUA_MAX_CONF_PORTS=${_tad_media_ports}
)
if(CMAKE_SYSTEM_NAME STREQUAL "Linux")
  # select() is capped at FD_SETSIZE (1024): use epoll, sized for the
  # RTP+RTCP sockets of every call plus signalling
  set(PJLIB_WITH_IOQUEUE epoll CACHE STRING "" FORCE)
  math(EXPR _tad_handles "${TAD_MAX_CALLS} * 4 + 64")
  add_compile_definitions(PJ_IOQUEUE_MAX_HANDLES=${_tad_handles})
endif()

add_subdirectory("${PJPROJECT_DIR}" pjproject EXCLUDE_FROM_ALL)

# Our fixes to pjproject. The submodule stays as released: a patched copy of
# a file, made in the build directory, is compiled in place of the original.
find_program(PATCH_PROGRAM patch REQUIRED)
file(MAKE_DIRECTORY "${CMAKE_CURRENT_BINARY_DIR}/patched")

# tad_patch(<library> <source file, from the pjproject directory> <patch>)
function(tad_patch lib source name)
  set(diff "${CMAKE_CURRENT_SOURCE_DIR}/patches/${name}")
  set(orig "${PJPROJECT_DIR}/${source}")
  get_filename_component(file "${source}" NAME)
  set(fixed "${CMAKE_CURRENT_BINARY_DIR}/patched/${file}")
  set_property(DIRECTORY APPEND PROPERTY CMAKE_CONFIGURE_DEPENDS
    "${diff}" "${orig}")
  execute_process(
    COMMAND "${PATCH_PROGRAM}" -s -F0 -o "${fixed}" "${orig}" "${diff}"
    RESULT_VARIABLE failed)
  if(failed)
    message(FATAL_ERROR "${diff} does not apply to this pjproject")
  endif()
  get_target_property(sources ${lib} SOURCES)
  set(before "${sources}")
  string(REPLACE "." "\\." file_re "${file}")
  list(FILTER sources EXCLUDE REGEX "(^|/)${file_re}$")
  if(sources STREQUAL before)
    message(FATAL_ERROR "${file} is not among the sources of ${lib}")
  endif()
  set_target_properties(${lib} PROPERTIES SOURCES "${sources}")
  target_sources(${lib} PRIVATE "${fixed}")
endfunction()

tad_patch(pjmedia pjmedia/src/pjmedia/transport_udp.c pjmedia-udp-start.patch)
tad_patch(pjsip pjsip/src/pjsip/sip_transport.c pjsip-closed-connection.patch)

# ---------------------------------------------------------------------------
# Options
# ---------------------------------------------------------------------------
option(TAD_SANITIZE "Build with AddressSanitizer and UndefinedBehaviorSanitizer" OFF)
option(TAD_BUILD_TESTS "Build unit tests" ON)

if(TAD_SANITIZE)
  set(TAD_SANITIZE_FLAGS -fsanitize=address,undefined -fno-omit-frame-pointer
                        -fno-sanitize-recover=undefined)
endif()

# ---------------------------------------------------------------------------
# tad_core: everything except main(), shared by the server and the tests
# ---------------------------------------------------------------------------
add_library(tad_core STATIC
  src/accjson.c
  src/accounts.c
  src/headers.c
  src/invite.c
  src/dtmf.c
  src/engine.c
  src/files.c
  src/http.c
  src/scenario.c
  src/session.c
  src/media.c
  src/node.c
  src/remote.c
  src/room.c
  src/route.c
  src/sources.c
  src/log.c
  src/settings.c
  src/tz.c
  src/version.c
  src/voicemail.c
  src/ws.c
  third_party/cjson/cJSON.c
)

target_include_directories(tad_core PUBLIC
  src/include
  third_party/cjson
)

# The version: -DTAD_VERSION=1.2.3 (the Dockerfile), or else from git, read
# when cmake is run (deploy/version.sh in the repository).
set(TAD_VERSION "" CACHE STRING "Version; empty: from git")
set(version "${TAD_VERSION}")
if(version STREQUAL "")
  execute_process(COMMAND "${CMAKE_CURRENT_SOURCE_DIR}/../../deploy/version.sh"
    OUTPUT_VARIABLE version OUTPUT_STRIP_TRAILING_WHITESPACE ERROR_QUIET)
endif()
if(version STREQUAL "")
  set(version dev)
endif()
message(STATUS "tad-node version: ${version}")
set_source_files_properties(src/version.c PROPERTIES
  COMPILE_DEFINITIONS "TAD_VERSION=\"${version}\"")

target_compile_options(tad_core PUBLIC
  -Wall -Wextra -Wno-unused-parameter ${TAD_SANITIZE_FLAGS})
target_link_options(tad_core PUBLIC ${TAD_SANITIZE_FLAGS})

find_package(CURL 7.87 REQUIRED)     # the control channel
find_package(OpenSSL REQUIRED)       # checksums; pjproject has it for TLS
target_link_libraries(tad_core PUBLIC Pj::pjsua-lib CURL::libcurl OpenSSL::Crypto m)

# ---------------------------------------------------------------------------
# tad-node
# ---------------------------------------------------------------------------
add_executable(tad-node src/main.c)
target_link_libraries(tad-node PRIVATE tad_core)

include(GNUInstallDirs)
install(TARGETS tad-node RUNTIME DESTINATION ${CMAKE_INSTALL_BINDIR})

# ---------------------------------------------------------------------------
# Tests
# ---------------------------------------------------------------------------
if(TAD_BUILD_TESTS)
  enable_testing()
  add_subdirectory(tests/unit)
endif()
