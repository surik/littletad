#!/bin/sh
# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
# Entry point of the caddy service: the web server in front of the control
# plane's page (README.md here, "Web page"), configured by the environment:
#   no WEB_DOMAIN   serves the page over HTTP on :8080
#   WEB_DOMAIN=d    serves https://d on 443 with a Let's Encrypt certificate
#                   (port 80 must reach it too; compose.public.yaml); needs a password
#   WEB_PASSWORD or WEB_PASSWORD_HASH (caddy hash-password): basic auth,
#                   user WEB_USER (default admin)
# TAD_LOG_FORMAT=json (default) or text.
set -eu
die() { echo "caddy: $*" >&2; exit 2; }

case "${TAD_LOG_FORMAT:-json}" in
  json) log="log {
		format append {
			wrap json {
				time_key time
				time_format 2006-01-02T15:04:05.000Z07:00
				level_format upper
			}
			app caddy
		}
	}" ;;
  text) log="log {
		format console
	}" ;;
  *) die "TAD_LOG_FORMAT=$TAD_LOG_FORMAT: text or json" ;;
esac

user="${WEB_USER:-admin}"
hash="${WEB_PASSWORD_HASH:-}"
if [ -z "$hash" ] && [ -n "${WEB_PASSWORD:-}" ]; then
  hash="$(printf '%s' "$WEB_PASSWORD" | caddy hash-password 2>/dev/null)" || die "cannot hash WEB_PASSWORD"
fi
if [ -n "${WEB_DOMAIN:-}" ] && [ -z "$hash" ]; then
  die "WEB_DOMAIN puts the page on the internet: set WEB_PASSWORD or WEB_PASSWORD_HASH"
fi
case "$user$hash" in *[[:space:]{}]*) die "WEB_USER and the password hash must not contain spaces or braces" ;; esac

site="http://:8080"
globals="auto_https off"
if [ -n "${WEB_DOMAIN:-}" ]; then
  site="$WEB_DOMAIN"
  globals="${WEB_EMAIL:+email $WEB_EMAIL}"
fi
auth=""
if [ -n "$hash" ]; then
  auth="basic_auth {
			$user $hash
		}"
fi
cat > /tmp/Caddyfile <<CADDY
{
	admin off
	persist_config off
	$globals
	$log
}
$site {
	# the nodes' control channel stays on the stack's network
	@node path /v1/node /v1/node/*
	handle @node {
		respond 404
	}
	handle /healthz {
		reverse_proxy control:8080
	}
	handle {
		$auth
		reverse_proxy control:8080
	}
}
CADDY
caddy fmt --overwrite /tmp/Caddyfile 2>/dev/null || true
exec caddy run --adapter caddyfile --config /tmp/Caddyfile
