# syntax=docker/dockerfile:1
# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
#
# The control plane of the compose stack, with the demo's accounts file and
# scenarios in /etc/littletad (mount your own over them). Context is the
# repository root; build.sh does it.
FROM golang:1.27-bookworm AS build
WORKDIR /src
COPY apps/tad-control/go.mod apps/tad-control/go.sum ./
RUN go mod download
COPY apps/tad-control/ ./
RUN CGO_ENABLED=0 go test ./...
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -ldflags "-X main.version=$VERSION" -o /out/tad-control ./cmd/tad-control
# the licences of the code linked into the binary go with it
RUN mkdir -p /out/licenses && cp /usr/local/go/LICENSE /out/licenses/go \
 && cp "$(go list -m -f '{{.Dir}}' github.com/gorilla/websocket)/LICENSE" /out/licenses/gorilla-websocket

FROM debian:trixie-slim
# The nodes run as the same user id: they write the recordings, the control
# plane marks and deletes them. compose.local.yaml may run them all as
# another one, which must be able to write into the volume too.
# config: for deploy/one-file, with SIP passwords in it.
RUN useradd --system --uid 10001 tad-control \
 && mkdir -p /var/lib/littletad/recordings /var/lib/littletad/sounds /var/lib/littletad/config \
 && chmod 0777 /var/lib/littletad/recordings /var/lib/littletad/sounds \
 && chown tad-control /var/lib/littletad/config && chmod 0700 /var/lib/littletad/config
COPY --from=build /out/tad-control /usr/local/bin/tad-control
# to check a mail server's certificate
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /out/licenses/ /usr/share/doc/tad-control/
COPY LICENSE /usr/share/doc/tad-control/
COPY deploy/all-in-one/accounts.json /etc/littletad/accounts.json
COPY demo/menu.json demo/conf.json demo/meeting.json demo/support.json demo/office.json demo/voicemail.json /etc/littletad/
USER tad-control
EXPOSE 8080
ENTRYPOINT ["tad-control"]
CMD ["-listen", ":8080", "-accounts", "/etc/littletad/accounts.json", "-recordings", "/var/lib/littletad/recordings", "-sounds", "/var/lib/littletad/sounds"]
