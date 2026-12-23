// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

package voicemail

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

const (
	id1 = "01a2942c-0000-7000-8000-000000000001"
	id2 = "01a2942c-0000-7000-8000-000000000002"
	id3 = "01a2942c-0000-7000-8000-000000000003"
)

func put(t *testing.T, file, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func leave(t *testing.T, dir, node, mailbox, id string, at int64) {
	b := filepath.Join(dir, node, "voicemail", mailbox, id)
	put(t, b+".wav", "RIFF"+id)
	put(t, b+".json", fmt.Sprintf(`{"id":"x","mailbox":"y","caller":"+4930123","at":%d,"duration_ms":4200}`, at))
}

func store(t *testing.T) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	return s, dir
}

// Messages of all nodes and mailboxes, the newest first; half-written and
// broken files are left out.
func TestList(t *testing.T) {
	s, dir := store(t)
	if l := s.List(); len(l) != 0 {
		t.Fatalf("empty directory: %v", l)
	}
	leave(t, dir, "n1", "main", id1, 1000)
	leave(t, dir, "n2", "home", id2, 3000)
	leave(t, dir, "n1", "main", id3, 2000)
	box := filepath.Join(dir, "n1", "voicemail", "main")
	put(t, filepath.Join(box, "01a2942c-0000-7000-8000-000000000004.part.wav"), "RIFF")
	put(t, filepath.Join(box, "01a2942c-0000-7000-8000-000000000005.json"), "{")
	put(t, filepath.Join(box, "notes.json"), "{}")
	put(t, filepath.Join(dir, "n1", "rec-1.wav"), "RIFF")

	l := s.List()
	if len(l) != 3 || l[0].ID != id2 || l[1].ID != id3 || l[2].ID != id1 {
		t.Fatalf("list %+v", l)
	}
	if m := l[0]; m.Node != "n2" || m.Mailbox != "home" || m.Caller != "+4930123" ||
		m.Duration().Seconds() != 4.2 || m.Time().Unix() != 3 || m.Heard {
		t.Errorf("message %+v", m)
	}
}

func TestHearAndDelete(t *testing.T) {
	s, dir := store(t)
	leave(t, dir, "n1", "main", id1, 1000)
	leave(t, dir, "n1", "main", id2, 2000)

	f, err := s.Audio("n1", "main", id1)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(f)
	f.Close()
	if string(b) != "RIFF"+id1 {
		t.Errorf("audio %q", b)
	}
	for range 2 {
		if err := s.SetHeard("n1", "main", id1); err != nil {
			t.Fatal(err)
		}
	}
	if l := s.List(); l[0].Heard || !l[1].Heard {
		t.Errorf("heard: %+v", l)
	}
	if err := s.Delete("n1", "main", id1); err != nil {
		t.Fatal(err)
	}
	if l := s.List(); len(l) != 1 || l[0].ID != id2 {
		t.Errorf("after delete: %+v", l)
	}
	left, _ := filepath.Glob(filepath.Join(dir, "n1", "voicemail", "main", id1+"*"))
	if len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
	for _, err := range []error{s.Delete("n1", "main", id1), s.SetHeard("n1", "main", id1)} {
		if !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("a deleted message: %v", err)
		}
	}
}

// Nothing outside the directory can be named, nor reached through a link.
func TestStaysInside(t *testing.T) {
	s, dir := store(t)
	out := t.TempDir()
	leave(t, out, "n1", "main", id1, 1000)
	leave(t, dir, "n1", "main", id2, 1000)
	for _, tc := range [][3]string{
		{"..", "main", id1}, {"n1/../n1", "main", id2}, {"", "main", id2}, {".", "main", id2},
		{"n1", "..", id2}, {"n1", "main/", id2}, {"n1", "main", "../main/" + id2}, {"n1", "main", ""},
	} {
		if err := s.Delete(tc[0], tc[1], tc[2]); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%q: %v", tc, err)
		}
	}
	if err := os.Symlink(filepath.Join(out, "n1"), filepath.Join(dir, "evil")); err != nil {
		t.Fatal(err)
	}
	if f, err := s.Audio("evil", "main", id1); err == nil {
		f.Close()
		t.Error("read through a link")
	}
	if err := s.Delete("evil", "main", id1); err == nil {
		t.Error("deleted through a link")
	}
	if l := s.List(); len(l) != 1 {
		t.Errorf("list %+v", l)
	}
	var none *Store
	if none.List() != nil {
		t.Error("a nil store has messages")
	}
	if _, err := none.Audio("n1", "main", id2); !errors.Is(err, fs.ErrNotExist) {
		t.Error(err)
	}
}
