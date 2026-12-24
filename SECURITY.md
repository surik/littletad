# Security

## Reporting a vulnerability

Please do not open a public issue. Use "Report a vulnerability" on the
repository's [Security tab](https://github.com/surik/littletad/security):
only the maintainer sees it. This is a small project run in spare time:
expect an answer within some days, not hours.

## Supported versions

Fixes go into the latest release only.

## Running it safely

- The status page has no password of its own. Do not put it on the internet
  without a password in front.
- By default an account takes calls from any address. Set `allow_from`
  ([apps/tad-node](apps/tad-node/README.md)), or let the firewall pass your
  provider only.
- Outgoing calls are off until `dial_allow` permits them. Keep that list as
  narrow as you can: open ones are used for toll fraud.
- `accounts.json` holds SIP passwords. Keep it readable by you only, and out
  of git.
