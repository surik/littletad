# syntax=docker/dockerfile:1
# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
#
# Speech from text for the control plane's page: Piper, five voices, and the
# server in front (README.md).
# Go builds for the other architecture by itself, and its tests run on this one
FROM --platform=$BUILDPLATFORM golang:1.27-bookworm AS build
WORKDIR /src
COPY go.mod *.go ./
RUN CGO_ENABLED=0 go vet ./... && CGO_ENABLED=0 go test ./...
ARG VERSION=dev
ARG TARGETARCH
RUN CGO_ENABLED=0 GOARCH=$TARGETARCH go build -ldflags "-X main.version=$VERSION" -o /out/tad-speech .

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

# One voice for each language.
# The recordings these voices learned from are in the public domain or under
# CC0 (README.md; dmitri's base voice: CC BY 4.0). Others there have other licences: look into their MODEL_CARD first, and
# into that of the voice they were made from.
FROM scratch AS voices
ARG VOICES=https://huggingface.co/rhasspy/piper-voices/resolve/6992629d6fdfcf57cbf19cae34e747a532a390f6
ARG DIR=/usr/share/littletad/voices
ADD --chmod=644 --checksum=sha256:6f52a751e2349abe7a76735eb09dc1875298c77ea2342ffd2fef79ff81b87f22 $VOICES/en/en_US/ljspeech/medium/en_US-ljspeech-medium.onnx $DIR/
ADD --chmod=644 --checksum=sha256:141d612cc0a95ed7efc1ca936b845c2364967f2e9217c5dbfcf69fc4d6c65860 $VOICES/en/en_US/ljspeech/medium/en_US-ljspeech-medium.onnx.json $DIR/
ADD --chmod=644 --checksum=sha256:fbee1529c89d36b3fe76d7e9f3f832dce17f44900a52d76a9bda735654766b4d $VOICES/en/en_US/ljspeech/medium/MODEL_CARD $DIR/en_US-ljspeech-medium.MODEL_CARD
ADD --chmod=644 --checksum=sha256:fd270eb3d1ebf91d763f8a0f949b1b1bebdfefaea18c3aaf8577dd34536e064f $VOICES/de/de_DE/thorsten/medium/de_DE-thorsten-medium.onnx $DIR/
ADD --chmod=644 --checksum=sha256:e5bb7410dcbbcc0be6f4544f6bc66612b315ab5cb3099ec44bb46d860bc7cca9 $VOICES/de/de_DE/thorsten/medium/de_DE-thorsten-medium.onnx.json $DIR/
ADD --chmod=644 --checksum=sha256:c638118fb06eb07d59e60270097c250cf2de81a037320a8a6306fec652ad13b0 $VOICES/de/de_DE/thorsten/medium/MODEL_CARD $DIR/de_DE-thorsten-medium.MODEL_CARD
ADD --chmod=644 --checksum=sha256:879bc365cb14d1380e3f5ed6044162ccf54c99f6161871569b7f830aec3ce841 $VOICES/ru/ru_RU/denis/medium/ru_RU-denis-medium.onnx $DIR/
ADD --chmod=644 --checksum=sha256:5891b94580ae739a8cdc5d17591db6800333f85164d13599aca893883d99b9eb $VOICES/ru/ru_RU/denis/medium/ru_RU-denis-medium.onnx.json $DIR/
ADD --chmod=644 --checksum=sha256:917110d5056810771fd3daea2644bbadf1341816b7631f2043b33be245903432 $VOICES/ru/ru_RU/denis/medium/MODEL_CARD $DIR/ru_RU-denis-medium.MODEL_CARD

# Piper and those voices, for a build that makes sounds itself:
# deploy/all-in-one/prompts.Dockerfile
FROM piper AS tools
RUN mkdir -p /usr/share/littletad/voices
COPY --from=voices --chmod=644 /usr/share/littletad/voices/* /usr/share/littletad/voices/
ENV LD_LIBRARY_PATH=/opt/piper/lib PATH=/opt/piper/bin:$PATH

FROM debian:trixie-slim
RUN apt-get update -qq && apt-get install -y -qq --no-install-recommends libstdc++6 >/dev/null \
 && rm -rf /var/lib/apt/lists/* \
 && useradd --system --uid 10001 tad-speech \
 && mkdir -p /usr/share/littletad/voices
# the files only: the directories of that stage are not readable for others
COPY --from=voices --chmod=644 /usr/share/littletad/voices/* /usr/share/littletad/voices/
ARG VOICES=https://huggingface.co/rhasspy/piper-voices/resolve/6992629d6fdfcf57cbf19cae34e747a532a390f6
ARG DIR=/usr/share/littletad/voices
ADD --chmod=644 --checksum=sha256:b9739443232a80a59c7d18810dd856899bf16a7964725f5ab81ea49b1351cb71 $VOICES/en/en_US/norman/medium/en_US-norman-medium.onnx $DIR/
ADD --chmod=644 --checksum=sha256:6c2db7f558a4a8deb9fe822583c1c5105f6c4e834dd0f9de8ad17a888ee9fe1d $VOICES/en/en_US/norman/medium/en_US-norman-medium.onnx.json $DIR/
ADD --chmod=644 --checksum=sha256:60eaf4d10009d1bd4a1aa555d337dae00f60421d72fee415b9139a021e7cb5d0 $VOICES/en/en_US/norman/medium/MODEL_CARD $DIR/en_US-norman-medium.MODEL_CARD
ADD --chmod=644 --checksum=sha256:9ed9941bac7373f2ec1be36627e0e71a349a59ca5522d4363fd50701db05193a $VOICES/ru/ru_RU/dmitri/medium/ru_RU-dmitri-medium.onnx $DIR/
ADD --chmod=644 --checksum=sha256:c3741c9c1558fc38e902fd80d39155c32a7d019d7d17e3a43eac66b7bd3fbe09 $VOICES/ru/ru_RU/dmitri/medium/ru_RU-dmitri-medium.onnx.json $DIR/
ADD --chmod=644 --checksum=sha256:4da875aca6642bd96f0327705e874cbbcc44bc1790ee1d08b3fc0eb266523e5d $VOICES/ru/ru_RU/dmitri/medium/MODEL_CARD $DIR/ru_RU-dmitri-medium.MODEL_CARD
COPY --from=piper /opt/piper /opt/piper
COPY --from=build /out/tad-speech /usr/local/bin/tad-speech
ENV LD_LIBRARY_PATH=/opt/piper/lib
USER tad-speech
EXPOSE 8090
ENTRYPOINT ["tad-speech", "-piper", "/opt/piper/bin/piper_exe"]
