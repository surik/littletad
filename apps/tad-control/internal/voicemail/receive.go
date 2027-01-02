// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

package voicemail

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
)

// What a node sends at most: about 3.5 hours, and its note.
const (
	maxAudio = 200 << 20
	maxNote  = 16 << 10
)

// Why a file of a node is not taken.
var (
	ErrName     = errors.New("not the name of a recording")
	ErrSize     = errors.New("too large")
	ErrContent  = errors.New("not a recording")
	ErrExists   = errors.New("there is another one of this name")
	ErrNoAudio  = errors.New("its .wav is not here")
	ErrBusy     = errors.New("it is being sent already")
	errTooShort = errors.New("it broke off")
)

// Receive takes a file of a node that shares no directory with us:
// voicemail/<mailbox>/<id>.wav or rooms/<room>/<id>.wav, and then the .json
// that makes it a message. It is on the disk when Receive returns. The same
// file once more is fine, another one in its place is not.
func (s *Store) Receive(node, file string, size int64, body io.Reader) error {
	p := strings.Split(file, "/")
	if s == nil || len(p) != 3 {
		return ErrName
	}
	to := *s
	switch p[0] {
	case "voicemail":
		to.dir, to.name = "voicemail", mailboxName
	case "rooms":
		to.dir, to.name = "rooms", roomName
	default:
		return ErrName
	}
	id, ext, _ := strings.Cut(p[2], ".")
	base, err := to.base(node, p[1], id)
	if err != nil || ext != "wav" && ext != "json" {
		return ErrName
	}
	if _, busy := receiving.LoadOrStore(base, true); busy {
		return ErrBusy
	}
	defer receiving.Delete(base)
	if ext == "json" {
		return to.receiveNote(base, id, size, body)
	}
	return to.receiveAudio(base, size, body)
}

func (s *Store) receiveAudio(base string, size int64, body io.Reader) error {
	if size > maxAudio {
		return ErrSize
	}
	var head [12]byte
	if size < 44 {
		return ErrContent
	}
	if _, err := io.ReadFull(body, head[:]); err != nil {
		return fmt.Errorf("%w: %w", errTooShort, err)
	}
	if string(head[:4]) != "RIFF" || string(head[8:]) != "WAVE" {
		return ErrContent
	}
	body = io.MultiReader(bytes.NewReader(head[:]), body)
	if _, err := s.root.Stat(base + ".json"); err == nil {
		return s.same(base+".wav", size, body)
	}
	return s.write(base+".wav", size, body)
}

func (s *Store) receiveNote(base, id string, size int64, body io.Reader) error {
	if size > maxNote {
		return ErrSize
	}
	b := make([]byte, size)
	if _, err := io.ReadFull(body, b); err != nil {
		return fmt.Errorf("%w: %w", errTooShort, err)
	}
	if _, err := s.root.Stat(base + ".json"); err == nil {
		return s.same(base+".json", size, bytes.NewReader(b))
	}
	var m Message
	if json.Unmarshal(b, &m) != nil || m.ID != id {
		return ErrContent
	}
	st, err := s.root.Stat(base + ".wav")
	if err != nil {
		return ErrNoAudio
	}
	if st.Size() != m.Bytes {
		return ErrContent
	}
	return s.write(base+".json", size, bytes.NewReader(b))
}

// write puts a file in its place when all of it is on the disk.
func (s *Store) write(name string, size int64, body io.Reader) error {
	if err := s.root.MkdirAll(path.Dir(name), 0o755); err != nil {
		return err
	}
	part := path.Join(path.Dir(name), "."+path.Base(name)+".part")
	f, err := s.root.OpenFile(part, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, io.LimitReader(body, size))
	if err == nil && n != size {
		err = errTooShort
	}
	if err == nil {
		err = f.Sync()
	}
	err = errors.Join(err, f.Close())
	if err == nil {
		err = s.root.Rename(part, name)
	}
	if err != nil {
		return errors.Join(err, s.root.Remove(part))
	}
	if d, err := s.root.Open(path.Dir(name)); err == nil {
		_ = d.Sync() // the name, too; not every file system can
		d.Close()
	}
	return nil
}

// same: is what comes what is there?
func (s *Store) same(name string, size int64, body io.Reader) error {
	f, err := s.root.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || st.Size() != size {
		return ErrExists
	}
	a, b := make([]byte, 32<<10), make([]byte, 32<<10)
	for left := size; left > 0; {
		n := min(left, int64(len(a)))
		if _, err := io.ReadFull(body, a[:n]); err != nil {
			return fmt.Errorf("%w: %w", errTooShort, err)
		}
		if _, err := io.ReadFull(f, b[:n]); err != nil {
			return err
		}
		if !bytes.Equal(a[:n], b[:n]) {
			return ErrExists
		}
		left -= n
	}
	return nil
}

// Counts is how many messages each mailbox of a node has here. It is not nil
// if there is a Store.
func (s *Store) Counts(node string) map[string]int {
	if s == nil {
		return nil
	}
	out := map[string]int{}
	if !nodeName.MatchString(node) {
		return out
	}
	files, _ := fs.Glob(s.root.FS(), node+"/"+s.dir+"/*/*.json")
	for _, f := range files {
		p := strings.Split(f, "/")
		if _, err := s.base(node, p[2], strings.TrimSuffix(p[3], ".json")); err == nil {
			out[p[2]]++
		}
	}
	return out
}
