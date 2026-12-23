// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

// Package voicemail reads the messages callers left. The nodes write them
// (docs/protocol.md 5.4) into a directory both sides see:
//
//	DIR/<node id>/voicemail/<mailbox>/<id>.wav
//	DIR/<node id>/voicemail/<mailbox>/<id>.json   who called, when, how long
//	DIR/<node id>/voicemail/<mailbox>/<id>.heard  empty; made here
//
// The directory is all there is: messages left while the control plane
// was away are in it too. A message is there when its .json is.
package voicemail

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Message is one message, as its .json has it.
type Message struct {
	Node       string `json:"node"`
	ID         string `json:"id"`
	Mailbox    string `json:"mailbox"`
	Call       string `json:"call"`
	Account    string `json:"account,omitempty"`
	Line       string `json:"line,omitempty"`
	Caller     string `json:"caller,omitempty"`
	Called     string `json:"called,omitempty"`
	At         int64  `json:"at"` // unix, ms
	DurationMS int64  `json:"duration_ms"`
	Bytes      int64  `json:"bytes"`
	Heard      bool   `json:"heard"`
}

// Time is when the caller began to speak.
func (m Message) Time() time.Time { return time.UnixMilli(m.At) }

// Duration is the length of the message.
func (m Message) Duration() time.Duration { return time.Duration(m.DurationMS) * time.Millisecond }

// Store is the directory of the nodes' recordings. A nil Store has no
// messages.
type Store struct{ root *os.Root }

// Open opens dir. Names cannot lead out of it, not through links either:
// the nodes write there.
func Open(dir string) (*Store, error) {
	r, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	return &Store{root: r}, nil
}

var (
	nodeName    = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9._-]*$`)
	mailboxName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,31}$`)
	idName      = regexp.MustCompile(`^[0-9a-f-]{36}$`)
)

// base is the path of a message without its extension; a name that is not
// one does not exist.
func base(node, mailbox, id string) (string, error) {
	if !nodeName.MatchString(node) || !mailboxName.MatchString(mailbox) || !idName.MatchString(id) {
		return "", fs.ErrNotExist
	}
	return path.Join(node, "voicemail", mailbox, id), nil
}

// List returns all messages, the newest first. What cannot be read is
// left out.
func (s *Store) List() []Message {
	if s == nil {
		return nil
	}
	var out []Message
	fsys := s.root.FS()
	files, _ := fs.Glob(fsys, "*/voicemail/*/*.json")
	for _, f := range files {
		p := strings.Split(f, "/")
		node, mailbox, id := p[0], p[2], strings.TrimSuffix(p[3], ".json")
		b, err := base(node, mailbox, id)
		if err != nil {
			continue
		}
		raw, err := fs.ReadFile(fsys, f)
		var m Message
		if err != nil || json.Unmarshal(raw, &m) != nil {
			continue
		}
		// the path names it, whatever the file says
		m.Node, m.Mailbox, m.ID = node, mailbox, id
		_, err = s.root.Stat(b + ".heard")
		m.Heard = err == nil
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].At != out[j].At {
			return out[i].At > out[j].At
		}
		return out[i].ID > out[j].ID
	})
	return out
}

// find is the path of an existing message, without its extension.
func (s *Store) find(node, mailbox, id string) (string, error) {
	if s == nil {
		return "", fs.ErrNotExist
	}
	b, err := base(node, mailbox, id)
	if err != nil {
		return "", err
	}
	_, err = s.root.Stat(b + ".json")
	return b, err
}

// Audio opens the recording of a message.
func (s *Store) Audio(node, mailbox, id string) (*os.File, error) {
	b, err := s.find(node, mailbox, id)
	if err != nil {
		return nil, err
	}
	return s.root.Open(b + ".wav")
}

// SetHeard marks a message as heard.
func (s *Store) SetHeard(node, mailbox, id string) error {
	b, err := s.find(node, mailbox, id)
	if err != nil {
		return err
	}
	f, err := s.root.OpenFile(b+".heard", os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	return f.Close()
}

// Delete removes a message for good. The .json goes last: if the audio
// cannot be deleted, the message is still listed.
func (s *Store) Delete(node, mailbox, id string) error {
	b, err := s.find(node, mailbox, id)
	if err != nil {
		return err
	}
	for _, ext := range []string{".wav", ".heard", ".json"} {
		if err := s.root.Remove(b + ext); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}
