// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

package node

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// CallLog keeps the ended calls in a file, one JSON object a line, the
// newest last, so the page has them after a restart. Calls older than keep
// are taken out: the file has callers' numbers.
type CallLog struct {
	path string
	keep time.Duration // 0: for ever

	mu      sync.Mutex
	trimmed time.Time
}

// loggedCall is a line of the file; times in ms since the epoch.
type loggedCall struct {
	Call     string `json:"call"`
	Node     string `json:"node"`
	Account  string `json:"account,omitempty"`
	Line     string `json:"line,omitempty"`
	From     string `json:"from,omitempty"`
	Called   string `json:"called,omitempty"`
	Outgoing bool   `json:"outgoing,omitempty"`
	Started  int64  `json:"started"`
	Ended    int64  `json:"ended"`
	TalkMS   int64  `json:"talk_ms"`
	Reason   string `json:"reason"`
	Code     int    `json:"code,omitempty"`
	Room     string `json:"room,omitempty"`

	NoMessage string `json:"no_message,omitempty"`
}

// OpenCallLog opens the file, made if it is not there, and takes the old
// calls out.
func OpenCallLog(path string, keep time.Duration) (*CallLog, error) {
	l := &CallLog{path: path, keep: keep}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	f.Close()
	return l, l.Trim()
}

// each calls fn with every line and its call; nil for a line that is none
// (cut short by a crash).
func (l *CallLog) each(fn func(line []byte, c *loggedCall)) error {
	f, err := os.Open(l.path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	s.Buffer(nil, 1<<20)
	for s.Scan() {
		c := &loggedCall{}
		if json.Unmarshal(s.Bytes(), c) != nil || c.Ended == 0 {
			c = nil
		}
		fn(s.Bytes(), c)
	}
	return s.Err()
}

func (l *CallLog) old(ended time.Time) bool {
	return l != nil && l.keep > 0 && time.Since(ended) > l.keep
}

// Trim takes the old calls, and lines that are no calls, out of the file.
func (l *CallLog) Trim() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.trim()
}

func (l *CallLog) trim() error {
	var kept bytes.Buffer
	err := l.each(func(line []byte, c *loggedCall) {
		if c != nil && !l.old(time.UnixMilli(c.Ended)) {
			kept.Write(line)
			kept.WriteByte('\n')
		}
	})
	if err != nil {
		return err
	}
	l.trimmed = time.Now()
	if st, err := os.Stat(l.path); err == nil && st.Size() == int64(kept.Len()) {
		return nil
	}
	tmp, err := os.CreateTemp(filepath.Dir(l.path), "."+filepath.Base(l.path)+".*") // 0600
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(kept.Bytes())
	if err2 := tmp.Close(); err == nil {
		err = err2
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), l.path)
}

// add writes a call to the end of the file.
func (l *CallLog) add(e EndedCall) error {
	b, err := json.Marshal(loggedCall{
		Call: e.ID, Node: e.Node, Account: e.Account, Line: e.Line,
		From: e.From, Called: e.Called, Outgoing: e.Outgoing,
		Started: e.Started.UnixMilli(), Ended: e.Ended.UnixMilli(),
		TalkMS: e.Talk.Milliseconds(), Reason: e.Reason, Code: e.Code, Room: e.LastRoom,
		NoMessage: e.NoMessage,
	})
	if err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if time.Since(l.trimmed) > 24*time.Hour {
		if err := l.trim(); err != nil {
			slog.Error("call log: old calls stay", "err", err)
		}
	}
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	if err2 := f.Close(); err == nil {
		err = err2
	}
	return err
}

// last returns the newest n calls, newest first.
func (l *CallLog) last(n int) ([]EndedCall, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var calls []EndedCall
	err := l.each(func(_ []byte, c *loggedCall) {
		if c == nil {
			return
		}
		calls = append(calls, EndedCall{
			ID: c.Call, Node: c.Node, Account: c.Account, Line: c.Line,
			From: c.From, Called: c.Called, Outgoing: c.Outgoing,
			Started: time.UnixMilli(c.Started), Ended: time.UnixMilli(c.Ended),
			Talk:   time.Duration(c.TalkMS) * time.Millisecond,
			Reason: c.Reason, Code: c.Code, LastRoom: c.Room,
			NoMessage: c.NoMessage,
		})
		if len(calls) > n {
			calls = calls[1:]
		}
	})
	for i, j := 0, len(calls)-1; i < j; i, j = i+1, j-1 {
		calls[i], calls[j] = calls[j], calls[i]
	}
	return calls, err
}
