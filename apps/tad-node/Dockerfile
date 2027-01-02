# syntax=docker/dockerfile:1
# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
#
# The media node. Build context: apps/tad-node.
#   docker build -t tad-node:dev apps/tad-node
#   docker build --build-arg SANITIZE=ON -t tad-node:asan apps/tad-node   # ASan+UBSan
# deploy/all-in-one/build.sh also passes the version (--build-arg VERSION=…).
# The demo node of the compose stack is built on top of this one:
# deploy/all-in-one/README.md

ARG SANITIZE=OFF

# ---- build -----------------------------------------------------------------
FROM debian:trixie-slim AS build
ARG SANITIZE

RUN apt-get update \
 && apt-get install -y --no-install-recommends \
      build-essential cmake ninja-build patch pkg-config \
      libssl-dev libcurl4-openssl-dev libopus-dev uuid-dev tzdata \
 && rm -rf /var/lib/apt/lists/*

WORKDIR /src
# third_party first: pjproject rarely changes and is the slow part
COPY third_party/ third_party/
RUN test -f third_party/pjproject/CMakeLists.txt \
 || (echo "pjproject submodule missing: git submodule update --init" >&2; exit 1)
COPY patches/ patches/
COPY CMakeLists.txt ./
COPY src/ src/
COPY tests/unit/ tests/unit/

RUN if [ "$SANITIZE" = "ON" ]; then type=Debug; else type=Release; fi \
 && cmake -S . -B build -G Ninja -DCMAKE_BUILD_TYPE=$type -DTAD_SANITIZE=$SANITIZE \
 && cmake --build build \
 && ctest --test-dir build --output-on-failure

# the version last: a new commit alone only links the binary again
ARG VERSION=dev
RUN cmake -S . -B build -DTAD_VERSION="$VERSION" >/dev/null \
 && cmake --build build \
 && if [ "$SANITIZE" = "ON" ]; then strip=""; else strip="--strip"; fi \
 && cmake --install build --prefix /opt/tad-node $strip

# the licences of the code linked into the binary go with it
RUN mkdir -p /opt/licenses && cp --parents third_party/cjson/LICENSE \
      $(find third_party/pjproject \( -name 'COPYING*' -o -name 'LICENSE*' \)) /opt/licenses/

# ---- runtime base ----------------------------------------------------------------
FROM debian:trixie-slim AS base
ARG SANITIZE

RUN apt-get update \
 && apt-get install -y --no-install-recommends libssl3t64 libcurl4t64 \
      ca-certificates libopus0 libuuid1 tzdata \
 && if [ "$SANITIZE" = "ON" ]; then \
      apt-get install -y --no-install-recommends libasan8 libubsan1; fi \
 && rm -rf /var/lib/apt/lists/* \
 && useradd --system --home /var/lib/littletad --create-home tad-node

# halt_on_error: any finding stops the server, so the tests notice it
ENV ASAN_OPTIONS=detect_leaks=0:halt_on_error=1:abort_on_error=0 \
    UBSAN_OPTIONS=print_stacktrace=1:halt_on_error=1

COPY --from=build /opt/tad-node/bin/tad-node /usr/local/bin/tad-node
COPY --from=build /opt/licenses/ /usr/share/doc/tad-node/
WORKDIR /etc/littletad

# ---- runtime (the default target) ---------------------------------------------------
FROM base
COPY examples/ /etc/littletad/
USER tad-node

# SIP signalling; RTP uses the pjsua default range starting at 4000/udp.
EXPOSE 5060/udp 5060/tcp

ENTRYPOINT ["tad-node", "--foreground"]
CMD ["--config=/etc/littletad/node.json"]
