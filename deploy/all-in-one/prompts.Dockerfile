# syntax=docker/dockerfile:1
# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
#
# The voice prompts of the demo and of the ready-made scenarios
# (demo/make-sounds.sh) in every language, for the published node image, which
# has none. Piper speaks them here, while this is built; the image has only the
# sound files. It runs once: copies those of PROMPT_LANG (en, de, ru)
# into the volume on /out and exits (deploy/one-file/compose.yaml).
# Context is the repository root; "build.sh prompts" does it.
# PIPER_IMAGE: the target "tools" of apps/tad-speech/Dockerfile.
ARG PIPER_IMAGE=tad-piper:build
FROM ${PIPER_IMAGE} AS sounds
RUN apt-get update -qq \
 && apt-get install -y -qq --no-install-recommends sox >/dev/null \
 && rm -rf /var/lib/apt/lists/*
COPY demo/make-sounds.sh demo/hold.wav /
ENV ENGINE=piper PIPER_VOICES=/usr/share/littletad/voices
RUN for lang in en de ru; do \
      PROMPT_LANG="$lang" bash /make-sounds.sh "/prompts/$lang" && rm "/prompts/$lang/.lang" || exit 1; \
    done

FROM busybox:1.38
COPY --from=sounds /prompts/ /prompts/
COPY LICENSE /usr/share/doc/tad-prompts/
ENV PROMPT_LANG=en
CMD ["sh", "-c", "case \"$PROMPT_LANG\" in en|de|ru) ;; *) echo \"PROMPT_LANG=$PROMPT_LANG: en, de or ru\" >&2; exit 2 ;; esac; cp /prompts/$PROMPT_LANG/*.wav /out/ && echo \"prompts: $PROMPT_LANG\""]
