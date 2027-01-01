// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

package voicemail

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"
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

// unzip reads an export: its files, and its messages.json.
func unzip(t *testing.T, b []byte) (map[string]string, []Exported) {
	t.Helper()
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for _, f := range z.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		text, err := io.ReadAll(r) // checks the CRC too
		if err != nil {
			t.Fatal(err)
		}
		files[f.Name] = string(text)
	}
	var list []Exported
	if err := json.Unmarshal([]byte(files["messages.json"]), &list); err != nil {
		t.Fatal(err)
	}
	delete(files, "messages.json")
	return files, list
}

// An export has every recording and says which is whose; since leaves the
// older ones out; a message without its recording is not in it.
func TestExport(t *testing.T) {
	s, dir := store(t)
	export := func(since int64) (map[string]string, []Exported) {
		t.Helper()
		var b bytes.Buffer
		n, err := s.Export(&b, since)
		if err != nil {
			t.Fatal(err)
		}
		files, list := unzip(t, b.Bytes())
		if n != len(list) || n != len(files) {
			t.Errorf("%d exported, %d listed, %d files", n, len(list), len(files))
		}
		return files, list
	}
	if files, list := export(0); len(files) != 0 || list == nil {
		t.Errorf("no messages: %v %v", files, list)
	}
	leave(t, dir, "n1", "main", id1, 1766325600000)
	leave(t, dir, "n2", "home", id2, 1766325660000)
	leave(t, dir, "n1", "main", id3, 1766325700000)
	os.Remove(filepath.Join(dir, "n1", "voicemail", "main", id3+".wav"))
	if err := s.SetHeard("n1", "main", id1); err != nil {
		t.Fatal(err)
	}
	files, list := export(0)
	const first = "n1/main/20251221-140000Z_+4930123_000000000001.wav"
	if files[first] != "RIFF"+id1 || files["n2/home/20251221-140100Z_+4930123_000000000002.wav"] != "RIFF"+id2 {
		t.Errorf("files %v", files)
	}
	if len(list) != 2 || list[1].File != first || list[1].ID != id1 || !list[1].Heard || list[0].Heard || list[1].Caller != "+4930123" {
		t.Errorf("messages.json %+v", list)
	}
	if _, list := export(1766325660000); len(list) != 1 || list[0].ID != id2 {
		t.Errorf("since: %+v", list)
	}
}

// What a caller sends as a number cannot lead out of the folder the file
// is unpacked to.
func TestExportName(t *testing.T) {
	for caller, want := range map[string]string{
		"../../etc/passwd": "etc-passwd", "": "unknown", "..": "unknown",
		`a\\b/c`: "a-b-c", "+49 30 123": "+49-30-123",
	} {
		m := Message{Node: "n1", Mailbox: "main", ID: id1, Caller: caller}
		if got := exportName(m); got != "n1/main/19700101-000000Z_"+want+"_000000000001.wav" {
			t.Errorf("%q: %s", caller, got)
		}
	}
}

// Old messages go with all their files, heard or not; the others stay, also
// one that does not say when it was left.
func TestExpire(t *testing.T) {
	s, dir := store(t)
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	const id4 = "01a2942c-0000-7000-8000-000000000004"
	leave(t, dir, "n1", "main", id1, now.AddDate(0, 0, -30).UnixMilli())
	leave(t, dir, "n2", "home", id2, now.AddDate(0, 0, -30).Add(time.Second).UnixMilli())
	leave(t, dir, "n1", "main", id3, 0)
	leave(t, dir, "n2", "home", id4, now.AddDate(0, 0, -400).UnixMilli())
	for _, mark := range []func(_, _, _ string) error{s.SetHeard, s.SetMailed} {
		if err := mark("n1", "main", id1); err != nil {
			t.Fatal(err)
		}
	}
	gone, err := s.Expire(now, 30)
	if err != nil || len(gone) != 2 || gone[0].ID != id1 || !gone[0].Heard || gone[1].ID != id4 || gone[1].Heard {
		t.Fatalf("gone %+v, %v", gone, err)
	}
	if l := s.List(); len(l) != 2 || l[0].ID != id2 || l[1].ID != id3 {
		t.Errorf("left %+v", l)
	}
	if f, _ := filepath.Glob(filepath.Join(dir, "*", "voicemail", "*", id1+"*")); len(f) != 0 {
		t.Errorf("files left: %v", f)
	}
	if gone, err := s.Expire(now, 30); err != nil || len(gone) != 0 {
		t.Errorf("again: %+v, %v", gone, err)
	}
	if gone, _ := s.Expire(now.Add(time.Second), 30); len(gone) != 1 || gone[0].ID != id2 {
		t.Errorf("a second later: %+v", gone)
	}
}

// One message that cannot be deleted is listed still, and the others go.
func TestExpireFails(t *testing.T) {
	s, dir := store(t)
	leave(t, dir, "n1", "main", id1, 1000)
	leave(t, dir, "n1", "main", id2, 2000)
	wav := filepath.Join(dir, "n1", "voicemail", "main", id2+".wav")
	if err := os.Remove(wav); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(wav, "x"), "") // a directory with something in it
	gone, err := s.Expire(time.Now(), 1)
	if err == nil || len(gone) != 1 || gone[0].ID != id1 {
		t.Errorf("gone %+v, %v", gone, err)
	}
	if l := s.List(); len(l) != 1 || l[0].ID != id2 {
		t.Errorf("left %+v", l)
	}
}

// What rooms recorded is kept apart from the messages, in the same way.
func TestRooms(t *testing.T) {
	s, dir := store(t)
	const id = "00000000-0000-0000-0000-0000000000aa"
	leave(t, dir, "n1", "home", "00000000-0000-0000-0000-0000000000bb", 1000)
	b := filepath.Join(dir, "n1", "rooms", "family.call", id)
	put(t, b+".wav", "RIFF")
	put(t, b+".json", `{"id":"x","room":"family.call","at":1000,"duration_ms":5000,"participants":3}`)
	r := s.Rooms()
	l := r.List()
	if len(l) != 1 || l[0].Mailbox != "family.call" || l[0].ID != id || l[0].Participants != 3 {
		t.Fatalf("%+v", l)
	}
	if len(s.List()) != 1 {
		t.Errorf("messages: %+v", s.List())
	}
	if n := exportName(l[0]); n != "n1/family.call/19700101-000001Z_0000000000aa.wav" {
		t.Error(n)
	}
	for _, room := range []string{"..", ".", "a/b", ""} {
		if _, err := r.Audio("n1", room, id); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("room %q: %v", room, err)
		}
	}
	if gone, err := r.Expire(time.UnixMilli(1000).AddDate(0, 0, 8), 7); len(gone) != 1 || err != nil {
		t.Errorf("expire: %v %v", gone, err)
	}
	if len(r.List()) != 0 || len(s.List()) != 1 {
		t.Error("the wrong one was deleted")
	}
	if (*Store)(nil).Rooms().List() != nil {
		t.Error("no store")
	}
}
