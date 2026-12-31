# syntax=docker/dockerfile:1
# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
#
# The media node of the compose stack, in two targets:
#   node   the node image with only a basic configuration (node.json: no
#          accounts; they come from the control plane) and no prompts: the
#          published image, whose sounds come from a volume
#   demo   the same with the demo prompts (the default target)
# Context is the repository root; build.sh does it.
ARG NODE_IMAGE=tad-node:dev

# ---- voice prompts of the demo (demo/make-sounds.sh, espeak-ng): en, de or ru -----
FROM debian:trixie-slim AS sounds
ARG PROMPT_LANG=en
RUN apt-get update \
 && apt-get install -y --no-install-recommends espeak-ng sox \
 && rm -rf /var/lib/apt/lists/*
COPY demo/make-sounds.sh demo/hold.wav /
RUN ENGINE=espeak PROMPT_LANG="$PROMPT_LANG" bash /make-sounds.sh /out/sounds \
 && rm /out/sounds/.lang

FROM ${NODE_IMAGE} AS node
USER root
RUN rm -f /etc/littletad/*
COPY LICENSE /usr/share/doc/tad-node/
COPY deploy/all-in-one/node.json /etc/littletad/
# the user id of the control plane's image: they share the recordings and
# the owner's sound files
RUN usermod --uid 10001 tad-node \
 && mkdir -p /var/lib/littletad/recordings /var/lib/littletad/sounds && chmod 0755 /var/lib/littletad \
 && chmod 0777 /var/lib/littletad/recordings /var/lib/littletad/sounds
USER tad-node
# connection and identity come from TAD_CONTROL_URL and TAD_NODE_ID
EXPOSE 5060/udp 5060/tcp

FROM node AS demo
COPY --from=sounds /out/sounds/ /usr/share/littletad/sounds/
