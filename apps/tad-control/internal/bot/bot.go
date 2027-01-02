// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

// Package bot keeps the bot (apps/tad-notification) informed, which brings the messages
// into chats: it says which there are, hands over the recordings the bot wants,
// and does what people have pressed there. There may be no bot: a nil *Client.
package bot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"littletad/tad-control/internal/voicemail"
)

const (
	every    = 2 * time.Second
	patience = 30 * time.Second // without an answer, before the page says so
	retry    = time.Minute      // what could not be done for the bot
)

// Health is how the nodes are, for somebody who asks in a chat.
type Health struct {
	Problems   []string `json:"problems"`
	Nodes      int      `json:"nodes"`
	Online     int      `json:"online"`
	Accounts   int      `json:"accounts"`
	Registered int      `json:"registered"`
	Calls      int      `json:"calls"`
}

// Source is where the bot's news comes from.
type Source struct {
	Messages  *voicemail.Store
	Caller    func(voicemail.Message) string // who left it, in words
	Mailboxes func() []string
	Health    func() Health
	Page      string // its address, or ""
}

// Summary is the bot at one messaging service.
type Summary struct {
	Title   string   `json:"title"`
	On      bool     `json:"on"`
	To      []string `json:"to"`
	Problem string   `json:"problem"`
}

type ref struct {
	Node    string `json:"node"`
	Mailbox string `json:"mailbox"`
	ID      string `json:"id"`
}

type message struct {
	ref
	From       string `json:"from"`
	At         int64  `json:"at"`
	DurationMS int64  `json:"duration_ms"`
	Heard      bool   `json:"heard"`
}

type news struct {
	Messages  []message `json:"messages"` // null: not said
	Mailboxes []string  `json:"mailboxes"`
	Health    Health    `json:"health"`
	Page      string    `json:"page,omitempty"`
}

type answer struct {
	Want struct {
		Messages bool  `json:"messages"`
		Audio    []ref `json:"audio"`
		Heard    []ref `json:"heard"`
		Delete   []ref `json:"delete"`
	} `json:"want"`
	Services map[string]Summary `json:"services"`
}

type Client struct {
	url  string
	http *http.Client
	src  Source

	want   bool // the bot wants to know the messages
	failed map[ref]time.Time

	mu       sync.Mutex
	services map[string]Summary
	answered time.Time
	problem  string
}

// New returns a client for the bot at addr; nil if there is none ("").
func New(addr string, src Source) (*Client, error) {
	if addr == "" {
		return nil, nil
	}
	u, err := url.Parse(addr)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" {
		return nil, fmt.Errorf("%q is not an http address", addr)
	}
	if src.Messages == nil {
		return nil, errors.New("needs -recordings")
	}
	return &Client{url: strings.TrimSuffix(addr, "/"), http: &http.Client{}, src: src,
		failed: map[ref]time.Time{}, answered: time.Now()}, nil
}

// Run talks to the bot until ctx ends.
func (c *Client) Run(ctx context.Context) {
	if c == nil {
		return
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		c.note(c.pass(ctx))
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (c *Client) note(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	was := c.problem
	switch {
	case err == nil:
		c.answered, c.problem = time.Now(), ""
	case time.Since(c.answered) > patience:
		c.problem = "the bot's container does not answer"
	}
	if was != c.problem {
		if c.problem != "" {
			slog.Error("bot: no answer", "err", err)
		} else {
			slog.Info("bot: it answers again")
		}
	}
}

func (c *Client) pass(ctx context.Context) error {
	n := news{Mailboxes: c.src.Mailboxes(), Health: c.src.Health(), Page: c.src.Page}
	if c.want {
		// what is not in the list is deleted in the chats, so it has to be whole
		if err := c.src.Messages.Check(); err != nil {
			slog.Error("bot: the recordings are not accessible", "err", err)
		} else {
			n.Messages = []message{}
			for _, m := range c.src.Messages.List() {
				n.Messages = append(n.Messages, message{ref{m.Node, m.Mailbox, m.ID}, c.src.Caller(m), m.At, m.DurationMS, m.Heard})
			}
		}
	}
	body, err := json.Marshal(n)
	if err != nil {
		return err
	}
	quick, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	resp, err := c.do(quick, http.MethodPost, "/sync", bytes.NewReader(body), -1)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var a answer
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&a); err != nil {
		return err
	}
	c.want = a.Want.Messages
	c.mu.Lock()
	c.services = a.Services
	c.mu.Unlock()
	c.each("heard", a.Want.Heard, func(r ref) error { return c.src.Messages.SetHeard(r.Node, r.Mailbox, r.ID) })
	c.each("deleted", a.Want.Delete, func(r ref) error { return c.src.Messages.Delete(r.Node, r.Mailbox, r.ID) })
	c.each("", a.Want.Audio, func(r ref) error { return c.audio(ctx, r) })
	return nil
}

// each does something for the bot; what fails is not tried every time.
func (c *Client) each(done string, list []ref, f func(ref) error) {
	for _, r := range list {
		if time.Since(c.failed[r]) < retry {
			continue
		}
		err := f(r)
		switch {
		case err == nil || errors.Is(err, fs.ErrNotExist): // deleted meanwhile
			delete(c.failed, r)
			if err == nil && done != "" {
				slog.Info("message "+done, "node", r.Node, "mailbox", r.Mailbox, "message", r.ID, "by", "bot")
			}
		case errors.Is(err, context.Canceled):
		default:
			c.failed[r] = time.Now()
			slog.Error("bot: cannot do what it asks for", "message", r.ID, "err", err)
		}
	}
}

// audio hands over a recording. The bot answers when it has sent it.
func (c *Client) audio(ctx context.Context, r ref) error {
	f, err := c.src.Messages.Audio(r.Node, r.Mailbox, r.ID)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	q := url.Values{"node": {r.Node}, "mailbox": {r.Mailbox}, "id": {r.ID}}
	resp, err := c.do(ctx, http.MethodPut, "/audio?"+q.Encode(), f, st.Size())
	if err == nil {
		resp.Body.Close()
	}
	return err
}

func (c *Client) do(ctx context.Context, method, path string, body io.Reader, size int64) (*http.Response, error) {
	if f, ok := body.(*os.File); ok { // closed by the caller
		body = io.NopCloser(f)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.url+path, body)
	if err != nil {
		return nil, err
	}
	if size >= 0 {
		req.ContentLength = size
	}
	resp, err := c.http.Do(req)
	if err == nil && resp.StatusCode/100 != 2 {
		resp.Body.Close()
		return nil, fmt.Errorf("the bot answered %s", resp.Status)
	}
	return resp, err
}

// Services are the messaging services the bot works with, by name.
func (c *Client) Services() map[string]Summary {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.services
}

// Problem is why there is nothing of the bot, "" if it answers.
func (c *Client) Problem() string {
	if c == nil {
		return ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.problem
}

var settingsPath = regexp.MustCompile(`^[a-z]+(/[a-z]+)*$`)

// Settings hands a request of the page on: path is a service, and what is
// to be done there ("telegram/code").
func (c *Client) Settings(w http.ResponseWriter, r *http.Request, path string) {
	if c == nil || !settingsPath.MatchString(path) {
		http.NotFound(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, r.Method, c.url+"/settings/"+path, http.MaxBytesReader(w, r.Body, 64<<10))
	if err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	resp, err := c.http.Do(req)
	if err != nil {
		slog.Error("bot: settings", "err", err)
		http.Error(w, "the bot does not answer", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	w.Header().Set("Content-Type", resp.Header.Get("Content-Type"))
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(resp.StatusCode)
	io.Copy(w, resp.Body)
}
