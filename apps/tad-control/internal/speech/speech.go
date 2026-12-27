// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

// Package speech has texts spoken by the speech server
// (apps/tad-speech), for those who do not want to record their own
// voice. There may be none: a nil *Client is one that is switched off.
package speech

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// MaxText is in characters: about two and a half minutes of speech, and
	// as long to wait for on a small machine.
	MaxText  = 2000
	maxBytes = 64 << 20
	timeout  = 5 * time.Minute
)

// ErrInvalid is about what was asked for, all else about the server.
var ErrInvalid = errors.New("invalid")

type Voice struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Language string `json:"language"` // as those who speak it call it
}

type Text struct {
	Text  string  `json:"text"`
	Voice string  `json:"voice"`
	Pace  float64 `json:"pace"` // 1: as the voice does it; 0: 1
}

type Client struct {
	url  string
	http *http.Client
}

// New returns a client for the server at addr; nil if there is none ("").
func New(addr string) (*Client, error) {
	if addr == "" {
		return nil, nil
	}
	u, err := url.Parse(addr)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" {
		return nil, fmt.Errorf("%q is not an http address", addr)
	}
	return &Client{strings.TrimSuffix(addr, "/"), &http.Client{Timeout: timeout}}, nil
}

func (c *Client) Voices(ctx context.Context) ([]Voice, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	b, err := c.do(ctx, http.MethodGet, "/voices", nil)
	if err != nil {
		return nil, err
	}
	var v []Voice
	if err := json.Unmarshal(b, &v); err != nil {
		return nil, fmt.Errorf("voices: %w", err)
	}
	return v, nil
}

// Speak returns a WAV file, at the rate the voice has.
func (c *Client) Speak(ctx context.Context, t Text) ([]byte, error) {
	t.Text = strings.TrimSpace(t.Text)
	if t.Text == "" {
		return nil, fmt.Errorf("%w: enter the text first", ErrInvalid)
	}
	if n := utf8.RuneCountInString(t.Text); n > MaxText {
		return nil, fmt.Errorf("%w: the text has %d characters, %d at most", ErrInvalid, n, MaxText)
	}
	if t.Pace == 0 {
		t.Pace = 1
	}
	if t.Pace < 0.5 || t.Pace > 2 {
		return nil, fmt.Errorf("%w: pace: 0.5 to 2", ErrInvalid)
	}
	body, err := json.Marshal(t)
	if err != nil {
		return nil, err
	}
	return c.do(ctx, http.MethodPost, "/speak", body)
}

func (c *Client) do(ctx context.Context, method, path string, body []byte) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.url+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes))
	if err != nil {
		return nil, err
	}
	switch resp.StatusCode {
	case http.StatusOK:
		return b, nil
	case http.StatusBadRequest:
		return nil, fmt.Errorf("%w: %s", ErrInvalid, bytes.TrimSpace(b[:min(len(b), 200)]))
	}
	return nil, fmt.Errorf("the speech server answered %s", resp.Status)
}
