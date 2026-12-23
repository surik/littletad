# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
foreach(name test_scenario test_dtmf test_ws test_tz test_log test_route test_sources test_rtp_start)
  add_executable(${name} ${name}.c)
  target_link_libraries(${name} PRIVATE tad_core)
  add_test(NAME ${name} COMMAND ${name})
endforeach()
