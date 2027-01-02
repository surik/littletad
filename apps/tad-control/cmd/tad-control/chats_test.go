// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"bytes"
	"net/http/httptest"
	"strings"
	"testing"

	"littletad/tad-control/internal/bot"
	"littletad/tad-control/internal/node"
	"littletad/tad-control/internal/voicemail"
)

func TestBotSettings(t *testing.T) {
	store, err := voicemail.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	c, err := bot.New("http://127.0.0.1:1", bot.Source{Messages: store})
	if err != nil {
		t.Fatal(err)
	}
	ask := func(c *bot.Client, password bool, method, origin string) int {
		r := httptest.NewRequest(method, "http://pbx.example.org/api/bot/telegram", nil)
		r.SetPathValue("path", "telegram")
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		botSettings(c, password)(w, r)
		return w.Code
	}
	for _, x := range []struct {
		c        *bot.Client
		password bool
		method   string
		origin   string
		want     int
	}{
		{nil, true, "GET", "", 404},
		{c, false, "GET", "", 409}, // the code would be in it
		{c, false, "POST", "", 409},
		{c, true, "POST", "https://evil.example", 403},
		{c, true, "DELETE", "", 405},
		{c, true, "GET", "", 502},
	} {
		if got := ask(x.c, x.password, x.method, x.origin); got != x.want {
			t.Errorf("%+v: %d", x, got)
		}
	}
}

func TestChatsOnThePage(t *testing.T) {
	page := func(s status) string {
		var b bytes.Buffer
		if err := statusPage.ExecuteTemplate(&b, "content", s); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	s := status{Voicemail: true}
	if strings.Contains(page(s), "data-bot") {
		t.Error("a button for no bot")
	}
	s.Bot = true
	s.Chats = map[string]bot.Summary{"telegram": {Title: "Telegram", On: true, To: []string{"Anna", "<b>"}, Problem: "Anna has blocked the bot"}}
	for _, want := range []string{"data-bot", "Telegram: Anna, &lt;b&gt;", "Anna has blocked the bot"} {
		if !strings.Contains(page(s), want) {
			t.Errorf("no %q", want)
		}
	}
	s.BotProblem = "the bot's container does not answer"
	if got := page(s); !strings.Contains(got, "does not answer") || strings.Contains(got, "has blocked") {
		t.Error("the bot is away")
	}
}

func TestHealth(t *testing.T) {
	h := health(node.Snapshot{Online: 1, Nodes: make([]node.Status, 2), Problems: []node.Problem{
		{Kind: "offline", Node: "home"}, {Kind: "registration", Account: "main", Numbers: []string{"+49 30 23125014"}}}})
	if h.Nodes != 2 || strings.Join(h.Problems, "|") != "node home is not connected|account main is not registered, +49 30 23125014 cannot be reached" {
		t.Errorf("%+v", h)
	}
}
