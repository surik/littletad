# syntax=docker/dockerfile:1
# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
#
# The messages callers leave, in a chat (README.md). Context: this directory.
# Go builds for the other architecture by itself, and its tests run on this one
FROM --platform=$BUILDPLATFORM golang:1.27-bookworm AS build
WORKDIR /src
COPY go.mod *.go ./
COPY internal ./internal
RUN CGO_ENABLED=0 go vet ./... && CGO_ENABLED=0 go test ./...
ARG VERSION=dev
ARG TARGETARCH
RUN CGO_ENABLED=0 GOARCH=$TARGETARCH go build -ldflags "-s -w -X main.version=$VERSION" -o /out/tad-bot . \
 && mkdir /out/licenses && cp /usr/local/go/LICENSE /out/licenses/go

FROM debian:trixie-slim
# opusenc makes the voice messages; its licences are in /usr/share/doc.
# The directory has the tokens: a new volume takes over its owner and mode.
RUN apt-get update -qq \
 && apt-get install -y -qq --no-install-recommends opus-tools >/dev/null \
 && rm -rf /var/lib/apt/lists/* \
 && useradd --system --uid 10001 tad-bot \
 && mkdir -p /var/lib/littletad/bot && chown tad-bot /var/lib/littletad/bot && chmod 0700 /var/lib/littletad/bot
COPY --from=build /out/tad-bot /usr/local/bin/tad-bot
COPY --from=build /out/licenses/ /usr/share/doc/tad-bot/
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
USER tad-bot
EXPOSE 8091
ENTRYPOINT ["tad-bot"]
