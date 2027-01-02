// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

// Package voicemail reads the messages callers left. The nodes write them
// (docs/protocol.md 6.1) into a directory both sides see, or
// send them to us (Receive):
//
//	DIR/<node id>/voicemail/<mailbox>/<id>.wav
//	DIR/<node id>/voicemail/<mailbox>/<id>.json   who called, when, how long
//	DIR/<node id>/voicemail/<mailbox>/<id>.heard  empty; made here
//	DIR/<node id>/voicemail/<mailbox>/<id>.mailed the same (package mail)
//	DIR/.mail-since                               when mail was turned on
//
// The directory is all there is: messages left while the control plane
// was away are in it too. A message is there when its .json is.
package voicemail

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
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
	Caller     string `json:"caller,omitempty"` // the user part of From, a number as the lines have it
	From       string `json:"from,omitempty"`   // the caller as SIP has them
	Called     string `json:"called,omitempty"`
	At         int64  `json:"at"` // unix, ms
	DurationMS int64  `json:"duration_ms"`
	Bytes      int64  `json:"bytes"`
	Heard      bool   `json:"heard"`
	Mailed     bool   `json:"mailed,omitempty"`
	// a recording of a room, whose id is then the Mailbox: the most people
	// at a time
	Participants int `json:"participants,omitempty"`
}

// Time is when the caller began to speak.
func (m Message) Time() time.Time { return time.UnixMilli(m.At) }

// Duration is the length of the message.
func (m Message) Duration() time.Duration { return time.Duration(m.DurationMS) * time.Millisecond }

// Store is the directory of the nodes' recordings. A nil Store has no
// messages.
type Store struct {
	root *os.Root
	dir  string         // below that of a node
	name *regexp.Regexp // of the directories in it
}

// Open opens dir. Names cannot lead out of it, not through links either:
// the nodes write there.
func Open(dir string) (*Store, error) {
	r, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	return &Store{r, "voicemail", mailboxName}, nil
}

// Rooms is the store of what was recorded in rooms. It is kept in the same
// way, with the id of a room in place of a mailbox.
func (s *Store) Rooms() *Store {
	if s == nil {
		return nil
	}
	return &Store{s.root, "rooms", roomName}
}

// receiving are the recordings being sent to us (Receive), by path: of two
// requests for the same one, one is left over from a broken connection.
var receiving sync.Map

var (
	nodeName    = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9._-]*$`)
	mailboxName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,31}$`)
	roomName    = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9._-]{0,62}$`)
	idName      = regexp.MustCompile(`^[0-9a-f-]{36}$`)
)

// base is the path of a message without its extension; a name that is not
// one does not exist.
func (s *Store) base(node, mailbox, id string) (string, error) {
	if !nodeName.MatchString(node) || !s.name.MatchString(mailbox) || !idName.MatchString(id) {
		return "", fs.ErrNotExist
	}
	return path.Join(node, s.dir, mailbox, id), nil
}

// List returns all messages, the newest first. What cannot be read is
// left out.
func (s *Store) List() []Message {
	if s == nil {
		return nil
	}
	var out []Message
	fsys := s.root.FS()
	files, _ := fs.Glob(fsys, "*/"+s.dir+"/*/*.json")
	for _, f := range files {
		p := strings.Split(f, "/")
		node, mailbox, id := p[0], p[2], strings.TrimSuffix(p[3], ".json")
		b, err := s.base(node, mailbox, id)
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
		_, err = s.root.Stat(b + ".mailed")
		m.Mailed = err == nil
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

// Check says whether the directory can be read: List leaves out what cannot.
func (s *Store) Check() error {
	_, err := fs.ReadDir(s.root.FS(), ".")
	return err
}

// find is the path of an existing message, without its extension.
func (s *Store) find(node, mailbox, id string) (string, error) {
	if s == nil {
		return "", fs.ErrNotExist
	}
	b, err := s.base(node, mailbox, id)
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

// Exported is a message in the messages.json of an export.
type Exported struct {
	Message
	File string `json:"file"` // its recording in the zip file
}

// notInName is what a caller's number may not bring into a file name.
var notInName = regexp.MustCompile(`[^A-Za-z0-9+]+`)

// exportName is <node>/<mailbox>/<time, UTC>_<caller>_<end of the id>.wav:
// in the order they were left, and never the same for two messages.
func exportName(m Message) string {
	if m.Participants > 0 { // a room, not a caller
		return path.Join(m.Node, m.Mailbox, m.Time().UTC().Format("20060102-150405Z")+"_"+m.ID[len(m.ID)-12:]+".wav")
	}
	caller := strings.Trim(notInName.ReplaceAllString(m.Caller, "-"), "-")
	if caller == "" {
		caller = "unknown"
	}
	if len(caller) > 40 {
		caller = caller[:40]
	}
	return path.Join(m.Node, m.Mailbox,
		m.Time().UTC().Format("20060102-150405Z")+"_"+caller+"_"+m.ID[len(m.ID)-12:]+".wav")
}

// Export writes the messages left at since (Unix time, ms) or later to w as
// a zip file: the recordings, and last messages.json, a list of Exported,
// the newest first. A message deleted meanwhile is left out. It returns how
// many are in it; after an error the file is not complete.
func (s *Store) Export(w io.Writer, since int64) (int, error) {
	z := zip.NewWriter(w)
	list := []Exported{}
	for _, m := range s.List() {
		if m.At < since {
			continue
		}
		name := exportName(m)
		err := s.export(z, m, name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return len(list), err
		}
		list = append(list, Exported{m, name})
	}
	f, err := z.CreateHeader(&zip.FileHeader{Name: "messages.json", Method: zip.Deflate, Modified: time.Now()})
	if err != nil {
		return len(list), err
	}
	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	if err := enc.Encode(list); err != nil {
		return len(list), err
	}
	return len(list), z.Close()
}

// export adds one recording, not compressed: that saves little on speech
// and would cost a small server its CPU while calls run.
func (s *Store) export(z *zip.Writer, m Message, name string) error {
	in, err := s.Audio(m.Node, m.Mailbox, m.ID)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store, Modified: m.Time()})
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return err
}

// SetHeard marks a message as heard.
func (s *Store) SetHeard(node, mailbox, id string) error {
	return s.mark(node, mailbox, id, ".heard")
}

// SetMailed marks a message as mailed.
func (s *Store) SetMailed(node, mailbox, id string) error {
	return s.mark(node, mailbox, id, ".mailed")
}

const mailSince = ".mail-since"

// MailSince is when mail was turned on: now, if that is not known yet. It
// is good even with an error.
func (s *Store) MailSince(now time.Time) (time.Time, error) {
	if b, err := fs.ReadFile(s.root.FS(), mailSince); err == nil {
		if ms, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64); err == nil {
			return time.UnixMilli(ms), nil
		}
	}
	return now, s.root.WriteFile(mailSince, []byte(strconv.FormatInt(now.UnixMilli(), 10)+"\n"), 0o644)
}

// NoMail forgets it: mail is off.
func (s *Store) NoMail() error {
	if err := s.root.Remove(mailSince); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func (s *Store) mark(node, mailbox, id, ext string) error {
	b, err := s.find(node, mailbox, id)
	if err != nil {
		return err
	}
	f, err := s.root.OpenFile(b+ext, os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	return f.Close()
}

// Expires is when a message left at that time is deleted if messages are
// kept for days. One without a time is kept: the zero time.
func (m Message) Expires(days int) time.Time {
	if m.At <= 0 {
		return time.Time{}
	}
	return m.Time().AddDate(0, 0, days)
}

// Expire deletes the messages older than days, heard or not, and returns
// them. One that cannot be deleted does not keep the others.
func (s *Store) Expire(now time.Time, days int) ([]Message, error) {
	var gone []Message
	var errs []error
	for _, m := range s.List() {
		at := m.Expires(days)
		if at.IsZero() || now.Before(at) {
			continue
		}
		err := s.Delete(m.Node, m.Mailbox, m.ID)
		switch {
		case err == nil:
			gone = append(gone, m)
		case !errors.Is(err, fs.ErrNotExist): // else deleted meanwhile
			errs = append(errs, err)
		}
	}
	return gone, errors.Join(errs...)
}

// Delete removes a message for good. The .json goes last: if the audio
// cannot be deleted, the message is still listed.
func (s *Store) Delete(node, mailbox, id string) error {
	b, err := s.find(node, mailbox, id)
	if err != nil {
		return err
	}
	for _, ext := range []string{".wav", ".heard", ".mailed", ".json"} {
		if err := s.root.Remove(b + ext); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}
