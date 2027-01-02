# tad-notification

Brings the messages callers leave into a chat, as voice messages. So far that is
Telegram, with a bot of your own. How to set it up:
[deploy/all-in-one, Telegram](../../deploy/all-in-one/README.md#telegram).

It is a small server in Go without dependencies. The control plane talks to it,
never the other way round:

- Every two seconds `POST /sync` says which messages there are and how the nodes
  are. The answer says what people have pressed in the chats ("✓ Heard", "Delete"),
  until the control plane has done it, and which recording is wanted.
- `PUT /audio` brings that recording. `opusenc` (opus-tools) makes a voice
  message of it, Ogg with Opus, some 3 KB a second.
- `/settings/telegram` is for the dialog on the page; the list is at the top of
  [main.go](main.go).

Chats can get only a notice instead (`/settings/telegram/notice`): then no recording is wanted, and
neither it nor the caller's number goes to the service.

So a chat is made to look like the list, whenever the list comes: a message that
was left, heard or deleted while one of the two was away is caught up on.

It asks nobody who they are. In the stacks only the control plane is on its
network; do not publish the port.

| Option | Environment | |
|---|---|---|
| `-listen` | | address, `:8091` |
| `-data` | | directory for the token, the chats and what was sent where: `telegram.json`, readable for its owner only; `/var/lib/littletad/notification` |
| `-telegram-api` | `TAD_TELEGRAM_API` | Telegram's server, or [one of your own](https://github.com/tdlib/telegram-bot-api) |
| `-opusenc` | | the program, `opusenc` |
| `-log-format` | `TAD_LOG_FORMAT` | `text` or `json`; neither has the token or a caller's number |
| | `TZ` | time zone of the times in chats; without it that of the browser that connected the bot |
| | `HTTPS_PROXY` | if Telegram can only be reached through a proxy |

## Another messaging service

`internal/bot` has everything that is not Telegram's: who gets what, the code that
adds a chat, buttons, retries, the file. `Messenger`
([messenger.go](internal/bot/messenger.go)) is what it needs of a service;
`internal/telegram` is the one there is. Another one is a package like it and a
line in `main.go`, with its own settings and file. The page has a dialog for Telegram
only.

## Test

```bash
cd apps/tad-notification && go test ./...            # without opusenc and Telegram
tests/all-in-one/run.sh -k telegram         # in the stack, with a server that answers as Telegram does
```
