# syntax=docker/dockerfile:1
# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
#
# Speech from text for the control plane's page: Piper, and the server in
# front, which also gets the voices (README.md).
# Go builds for the other architecture by itself, and its tests run on this one
FROM --platform=$BUILDPLATFORM golang:1.27-bookworm AS build
WORKDIR /src
COPY go.mod *.go ./
RUN CGO_ENABLED=0 go vet ./... && CGO_ENABLED=0 go test ./...
ARG VERSION=dev
ARG TARGETARCH
RUN CGO_ENABLED=0 GOARCH=$TARGETARCH go build -ldflags "-s -w -X main.version=$VERSION" -o /out/tad-speech . && mkdir /out/voices

# Piper's program, release 1.9.2. Its build fetches espeak-ng and Open JTalk by
# commit, and ONNX Runtime 1.22.0 by checksum. Look before you take a newer
# ONNX Runtime: later ones report to Microsoft unless told not to.
FROM debian:trixie-slim AS piper
RUN apt-get update -qq \
 && apt-get install -y -qq --no-install-recommends ca-certificates cmake g++ git make >/dev/null
RUN git init -q /src && cd /src \
 && git fetch -q --depth 1 https://github.com/OHF-Voice/piper1-gpl d38c23a6bfcd8f35341a01f44136883a622402bd \
 && git checkout -q FETCH_HEAD
RUN cmake -S /src/libpiper -B /build -DCMAKE_BUILD_TYPE=Release -DCMAKE_INSTALL_PREFIX=/opt/piper >/dev/null \
 && cmake --build /build -j"$(nproc)" >/dev/null \
 && cmake --install /build >/dev/null \
 && rm -r /opt/piper/include \
 && ln -s ../share/espeak-ng-data /opt/piper/bin/espeak-ng-data \
 && mkdir /opt/piper/licenses \
 && cp /src/COPYING /src/libpiper/lib/onnxruntime-*/LICENSE /src/libpiper/lib/onnxruntime-*/ThirdPartyNotices.txt /opt/piper/licenses/ \
 && cp /build/open_jtalk/src/openjtalk_external/src/COPYING /opt/piper/licenses/open-jtalk

# Piper and a voice for each language, for a build that makes sounds itself:
# deploy/all-in-one/prompts.Dockerfile
FROM --platform=$BUILDPLATFORM build AS voices
RUN mkdir /voices && go run . -voices /voices -get en_US-ljspeech-medium,de_DE-thorsten-medium,ru_RU-denis-medium
FROM piper AS tools
COPY --from=voices /voices /usr/share/littletad/voices
ENV LD_LIBRARY_PATH=/opt/piper/lib PATH=/opt/piper/bin:$PATH

# The voices are not in the image, 60 MB each: -get loads those you want into
# a volume. A new volume takes over this empty directory's owner.
FROM gcr.io/distroless/cc-debian13
COPY --from=piper /opt/piper /opt/piper
COPY --from=build /out/tad-speech /usr/local/bin/tad-speech
COPY --from=build --chown=10001:10001 /out/voices /usr/share/littletad/voices
ENV LD_LIBRARY_PATH=/opt/piper/lib
USER 10001:10001
EXPOSE 8090
ENTRYPOINT ["tad-speech", "-piper", "/opt/piper/bin/piper_exe"]
