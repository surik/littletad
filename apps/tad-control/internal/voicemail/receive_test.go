// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

package voicemail

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const wavText = "RIFF....WAVE and then at least thirty-two more bytes"

func note(id string, bytes int) string {
	return fmt.Sprintf(`{"id":%q,"at":5,"duration_ms":100,"bytes":%d}`, id, bytes)
}

func TestReceive(t *testing.T) {
	s, dir := store(t)
	get := func(file, body string) error {
		return s.Receive("home", file, int64(len(body)), strings.NewReader(body))
	}
	box := "voicemail/sales/" + id1
	json := note(id1, len(wavText))
	if err := get(box+".json", json); !errors.Is(err, ErrNoAudio) {
		t.Errorf("note first: %v", err)
	}
	// one that broke off is not there, and the next try is fine
	err := s.Receive("home", box+".wav", int64(len(wavText)), strings.NewReader(wavText[:30]))
	if err == nil || errors.Is(err, ErrContent) {
		t.Errorf("broken off: %v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "home/voicemail/sales/*")); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
	if left, _ := os.ReadDir(filepath.Join(dir, "home/voicemail/sales")); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
	if err := get(box+".wav", wavText); err != nil {
		t.Fatal(err)
	}
	if n := len(s.List()); n != 0 {
		t.Errorf("a message without its note: %d", n)
	}
	for _, bad := range []string{"{", note(id2, len(wavText)), note(id1, 3), "[]"} {
		if err := get(box+".json", bad); !errors.Is(err, ErrContent) {
			t.Errorf("note %s: %v", bad, err)
		}
	}
	for range 2 { // the answer got lost, and it is sent again
		if err := errors.Join(get(box+".wav", wavText), get(box+".json", json)); err != nil {
			t.Fatal(err)
		}
	}
	l := s.List()
	if len(l) != 1 || l[0].Node != "home" || l[0].Mailbox != "sales" || l[0].At != 5 {
		t.Fatalf("%+v", l)
	}
	// nothing takes the place of a message
	other := strings.ToUpper(wavText)
	if err := get(box+".wav", other); !errors.Is(err, ErrExists) {
		t.Errorf("another recording: %v", err)
	}
	if err := get(box+".json", strings.Replace(json, "5", "6", 1)); !errors.Is(err, ErrExists) {
		t.Errorf("another note: %v", err)
	}
	f, err := s.Audio("home", "sales", id1)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if b, _ := io.ReadAll(f); string(b) != wavText {
		t.Errorf("%s", b)
	}

	room := "rooms/team.1/" + id2
	if err := errors.Join(get(room+".wav", wavText), get(room+".json", note(id2, len(wavText)))); err != nil {
		t.Fatal(err)
	}
	if l := s.Rooms().List(); len(l) != 1 || l[0].Mailbox != "team.1" {
		t.Errorf("%+v", l)
	}
	if c := s.Counts("home"); len(c) != 1 || c["sales"] != 1 {
		t.Errorf("%v", c)
	}
	if c := s.Counts("*"); c == nil || len(c) != 0 {
		t.Errorf("%v", c)
	}
}

func TestReceiveRefuses(t *testing.T) {
	s, dir := store(t)
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, "linked")); err != nil {
		t.Fatal(err)
	}
	ok := "voicemail/sales/" + id1 + ".wav"
	for _, c := range []struct {
		node, file, body string
		size             int64
		want             error // nil: any
	}{
		{"home", "../other/" + ok, wavText, 0, ErrName},
		{"home", "voicemail/../" + id1 + ".wav", wavText, 0, ErrName},
		{"home", "voicemail/sales/../" + id1 + ".wav", wavText, 0, ErrName},
		{"home", "voicemail/sales/x.wav", wavText, 0, ErrName},
		{"home", "voicemail/sales/" + id1 + ".heard", wavText, 0, ErrName},
		{"home", "voicemail/sales/" + id1, wavText, 0, ErrName},
		{"home", "voicemail/sales/" + id1 + ".wav.json", wavText, 0, ErrName},
		{"home", "mail/sales/" + id1 + ".wav", wavText, 0, ErrName},
		{"home", "rooms/.room/" + id1 + ".wav", wavText, 0, ErrName},
		{"home", "", wavText, 0, ErrName},
		{"..", ok, wavText, 0, ErrName},
		{"a/b", ok, wavText, 0, ErrName},
		{"home", ok, strings.Repeat("no sound ", 9), 0, ErrContent},
		{"home", ok, "RIFF", 0, ErrContent},
		{"home", ok, wavText, maxAudio + 1, ErrSize},
		{"home", "voicemail/sales/" + id1 + ".json", "{}", maxNote + 1, ErrSize},
		{"linked", ok, wavText, 0, nil},
	} {
		if c.size == 0 {
			c.size = int64(len(c.body))
		}
		err := s.Receive(c.node, c.file, c.size, strings.NewReader(c.body))
		if err == nil || c.want != nil && !errors.Is(err, c.want) {
			t.Errorf("%s %s: %v, want %v", c.node, c.file, err, c.want)
		}
	}
	if l, _ := os.ReadDir(outside); len(l) != 0 {
		t.Errorf("outside: %v", l)
	}
	if err := (*Store)(nil).Receive("home", ok, 1, strings.NewReader("x")); err == nil {
		t.Error("taken without a directory")
	}
}

// While one request writes a recording, a second one for it waits its turn.
func TestReceiveOnceAtATime(t *testing.T) {
	s, _ := store(t)
	r, w := io.Pipe()
	done := make(chan error)
	file := "voicemail/sales/" + id1 + ".wav"
	go func() { done <- s.Receive("home", file, int64(len(wavText)), r) }()
	io.WriteString(w, wavText[:20])
	if err := s.Receive("home", file, int64(len(wavText)), strings.NewReader(wavText)); !errors.Is(err, ErrBusy) {
		t.Error(err)
	}
	io.WriteString(w, wavText[20:])
	if err := <-done; err != nil {
		t.Error(err)
	}
}
