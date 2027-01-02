// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

// Package telegram is a bot at Telegram (https://core.telegram.org/bots/api).
// It asks for news itself, so it needs no address of its own.
package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"littletad/tad-notification/internal/bot"
)

// API is Telegram's own server.
const API = "https://api.telegram.org"

const pollFor = 50 * time.Second

type Bot struct {
	base string // with the token in it: not for the log
	http *http.Client
}

var tokenLike = regexp.MustCompile(`^[0-9]+:[A-Za-z0-9_-]{30,}$`)

// New takes the token that @BotFather gives; it connects to nothing.
func New(api, token string) (*Bot, error) {
	if !tokenLike.MatchString(token) {
		return nil, errors.New("this is not a token of @BotFather: they look like 123456789:AAF…")
	}
	return &Bot{strings.TrimSuffix(api, "/") + "/bot" + token + "/", &http.Client{}}, nil
}

type answer struct {
	OK          bool            `json:"ok"`
	Result      json.RawMessage `json:"result"`
	Code        int             `json:"error_code"`
	Description string          `json:"description"`
	Parameters  struct {
		RetryAfter int `json:"retry_after"`
	} `json:"parameters"`
}

type params map[string]any

func (b *Bot) call(ctx context.Context, method string, p params, out any) error {
	body, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return b.do(ctx, method, "application/json", body, out)
}

func (b *Bot) do(ctx context.Context, method, contentType string, body []byte, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.base+method, bytes.NewReader(body))
	if err != nil {
		return errors.New(method + ": not a request") // err has the address, and so the token
	}
	req.Header.Set("Content-Type", contentType)
	resp, err := b.http.Do(req)
	if err != nil {
		var u *url.Error // likewise
		if errors.As(err, &u) {
			err = u.Err
		}
		return fmt.Errorf("%s: %w", method, err)
	}
	defer resp.Body.Close()
	var a answer
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&a); err != nil {
		if resp.StatusCode == http.StatusRequestEntityTooLarge {
			return fmt.Errorf("%s: %w: too large", method, bot.ErrRefused)
		}
		return fmt.Errorf("%s: %s, and not as Telegram answers: %w", method, resp.Status, err)
	}
	if a.OK {
		if out == nil {
			return nil
		}
		return json.Unmarshal(a.Result, out)
	}
	return fmt.Errorf("%s: %w", method, a.error())
}

func (a answer) error() error {
	kind := error(nil)
	switch said := strings.ToLower(a.Description); {
	case a.Code == 401 || a.Code == 404:
		kind = bot.ErrToken
	case a.Code == 403, a.Code == 400 && strings.Contains(said, "chat not found"):
		kind = bot.ErrBlocked
	case a.Code == 409:
		kind = bot.ErrTwice
	case a.Code == 429:
		kind = bot.RetryError{After: time.Duration(max(1, a.Parameters.RetryAfter)) * time.Second}
	case a.Code == 400 || a.Code == 413:
		kind = bot.ErrRefused
	default:
		return fmt.Errorf("%d %s", a.Code, a.Description)
	}
	return fmt.Errorf("%w (%d %s)", kind, a.Code, a.Description)
}

func (b *Bot) Check(ctx context.Context) (bot.Me, error) {
	var me struct {
		ID       int64  `json:"id"`
		Username string `json:"username"`
	}
	if err := b.call(ctx, "getMe", params{}, &me); err != nil {
		return bot.Me{}, err
	}
	// a program that has Telegram call it: taking its bot would break it
	var hook struct {
		URL string `json:"url"`
	}
	if err := b.call(ctx, "getWebhookInfo", params{}, &hook); err != nil {
		return bot.Me{}, err
	}
	if hook.URL != "" {
		return bot.Me{}, fmt.Errorf("%w (it has a webhook)", bot.ErrTwice)
	}
	type command struct {
		Command     string `json:"command"`
		Description string `json:"description"`
	}
	err := b.call(ctx, "setMyCommands", params{"commands": []command{
		{"messages", "What is new"}, {"status", "Nodes and accounts"}}}, nil)
	return bot.Me{ID: strconv.FormatInt(me.ID, 10), Name: me.Username}, err
}

func (b *Bot) Link(name, code string) string {
	return "https://t.me/" + url.PathEscape(name) + "?start=" + url.QueryEscape(code)
}

type person struct {
	First    string `json:"first_name"`
	Last     string `json:"last_name"`
	Username string `json:"username"`
}

type message struct {
	ID   int64 `json:"message_id"`
	Chat struct {
		ID   int64  `json:"id"`
		Type string `json:"type"`
	} `json:"chat"`
	From person `json:"from"`
	Text string `json:"text"`
}

type update struct {
	ID      int64    `json:"update_id"`
	Message *message `json:"message"`
	Pressed *struct {
		ID      string   `json:"id"`
		From    person   `json:"from"`
		Message *message `json:"message"`
		Data    string   `json:"data"`
	} `json:"callback_query"`
	Member *struct {
		message
		New struct {
			Status string `json:"status"`
		} `json:"new_chat_member"`
	} `json:"my_chat_member"`
}

func (b *Bot) Run(ctx context.Context, got func(bot.Event), state func(error)) {
	offset, wait := int64(0), time.Second
	for ctx.Err() == nil {
		var list []update
		asked, cancel := context.WithTimeout(ctx, pollFor+15*time.Second)
		err := b.call(asked, "getUpdates", params{"offset": offset, "timeout": int(pollFor.Seconds()),
			"allowed_updates": []string{"message", "callback_query", "my_chat_member"}}, &list)
		cancel()
		if ctx.Err() != nil {
			return
		}
		state(err)
		if err != nil {
			pause := wait
			var r bot.RetryError
			if errors.As(err, &r) {
				pause = r.After
			}
			select {
			case <-ctx.Done():
			case <-time.After(pause):
			}
			wait = min(2*wait, time.Minute)
			continue
		}
		wait = time.Second
		for _, u := range list {
			offset = u.ID + 1
			if e, ok := b.event(ctx, u); ok {
				got(e)
			}
		}
	}
}

// event: only chats with one person count. In a group everybody could hear the
// messages, and delete them.
func (b *Bot) event(ctx context.Context, u update) (bot.Event, bool) {
	var e bot.Event
	var m *message
	var who person
	switch {
	case u.Message != nil:
		m, who = u.Message, u.Message.From
		e.Text = m.Text
	case u.Pressed != nil && u.Pressed.Message != nil:
		m, who = u.Pressed.Message, u.Pressed.From
		e.Press, e.Message = u.Pressed.Data, strconv.FormatInt(m.ID, 10)
		// the button waits for this
		quick, cancel := context.WithTimeout(ctx, 10*time.Second)
		b.call(quick, "answerCallbackQuery", params{"callback_query_id": u.Pressed.ID}, nil)
		cancel()
	case u.Member != nil:
		m, who = &u.Member.message, u.Member.From
		e.Blocked = u.Member.New.Status == "kicked"
	}
	if m == nil || m.Chat.Type != "private" {
		return e, false
	}
	e.Chat = strconv.FormatInt(m.Chat.ID, 10)
	e.Name = strings.TrimSpace(who.First + " " + who.Last)
	if who.Username != "" {
		e.Who = "@" + who.Username
	}
	return e, true
}

// keyboard has the buttons in one row; none takes them away.
func keyboard(b []bot.Button) any {
	type key struct {
		Text string `json:"text"`
		Data string `json:"callback_data"`
	}
	rows := [][]key{}
	if len(b) > 0 {
		row := []key{}
		for _, x := range b {
			row = append(row, key{x.Text, x.Press})
		}
		rows = append(rows, row)
	}
	return map[string]any{"inline_keyboard": rows}
}

func (b *Bot) Voice(ctx context.Context, chat string, ogg []byte, length time.Duration, text string, btn []bot.Button) (string, error) {
	id, err := b.upload(ctx, "sendVoice", "voice", chat, ogg, length, text, btn)
	if err != nil && strings.Contains(err.Error(), "VOICE_MESSAGES_FORBIDDEN") { // a setting of theirs
		return b.upload(ctx, "sendDocument", "document", chat, ogg, 0, text, btn)
	}
	return id, err
}

func (b *Bot) upload(ctx context.Context, method, field, chat string, ogg []byte, length time.Duration, text string, btn []bot.Button) (string, error) {
	keys, err := json.Marshal(keyboard(btn))
	if err != nil {
		return "", err
	}
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	w.WriteField("chat_id", chat)
	w.WriteField("caption", text)
	w.WriteField("reply_markup", string(keys))
	if length > 0 {
		w.WriteField("duration", strconv.Itoa(int(length.Round(time.Second).Seconds())))
	}
	f, err := w.CreateFormFile(field, "message.ogg")
	if err != nil {
		return "", err
	}
	f.Write(ogg)
	w.Close()
	var m message
	err = b.do(ctx, method, w.FormDataContentType(), body.Bytes(), &m)
	return strconv.FormatInt(m.ID, 10), err
}

func (b *Bot) Text(ctx context.Context, chat, text string, btn []bot.Button) (string, error) {
	if r := []rune(text); len(r) > 4000 { // 4096 is the limit
		text = string(r[:4000]) + "…"
	}
	p := params{"chat_id": chat, "text": text, "link_preview_options": params{"is_disabled": true}}
	if len(btn) > 0 {
		p["reply_markup"] = keyboard(btn)
	}
	var m message
	err := b.call(ctx, "sendMessage", p, &m)
	return strconv.FormatInt(m.ID, 10), err
}

func (b *Bot) Edit(ctx context.Context, chat, id string, voice bool, text string, btn []bot.Button) error {
	method, field := "editMessageText", "text"
	if voice {
		method, field = "editMessageCaption", "caption"
	}
	p := params{"chat_id": chat, "message_id": json.Number(id), field: text, "reply_markup": keyboard(btn)}
	if !voice {
		p["link_preview_options"] = params{"is_disabled": true}
	}
	err := b.call(ctx, method, p, nil)
	if err != nil && strings.Contains(err.Error(), "message is not modified") {
		return nil
	}
	return err
}

func (b *Bot) Delete(ctx context.Context, chat, id string) error {
	return b.call(ctx, "deleteMessage", params{"chat_id": chat, "message_id": json.Number(id)}, nil)
}
