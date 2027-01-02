// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

package sounds

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"littletad/tad-control/internal/proto"
)

// file is a WAV file of n bytes of samples, with the fields given.
func file(format, channels, rate, bits, n int) []byte {
	b := append(header(n), bytes.Repeat([]byte{1, 2}, n/2)...)
	binary.LittleEndian.PutUint16(b[20:], uint16(format))
	binary.LittleEndian.PutUint16(b[22:], uint16(channels))
	binary.LittleEndian.PutUint32(b[24:], uint32(rate))
	binary.LittleEndian.PutUint16(b[34:], uint16(bits))
	return b
}

func open(t *testing.T) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	return s, dir
}

func TestSaveListDelete(t *testing.T) {
	s, dir := open(t)
	good := file(1, 1, Rate, 16, 16000)
	if err := s.Save("greeting.wav", good); err != nil {
		t.Fatal(err)
	}
	uses := map[string][]string{"greeting.wav": {"voicemail: Greeting"}, "thanks.wav": {"voicemail: thanks"}, "de/bye.wav": {"x: y"}}
	l := s.List(uses)
	if len(l) != 3 {
		t.Fatalf("%+v", l)
	}
	if g := l[1]; g.Name != "greeting.wav" || !g.Own || g.DurationMS != 1000 || g.Changed == 0 || len(g.Uses) != 1 || !g.Editable {
		t.Errorf("%+v", g)
	}
	if g := l[2]; g.Name != "thanks.wav" || g.Own || !g.Editable {
		t.Errorf("%+v", g)
	}
	if g := l[0]; g.Editable {
		t.Errorf("a name in a directory: %+v", g)
	}
	f, err := s.Audio("greeting.wav")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(f)
	f.Close()
	if !bytes.Equal(b, good) {
		t.Error("not the file that was saved")
	}
	// the nodes may run as another user
	if st, _ := os.Stat(filepath.Join(dir, "greeting.wav")); st.Mode().Perm()&0o044 != 0o044 {
		t.Errorf("mode %v", st.Mode())
	}
	if err := s.Delete("greeting.wav"); err != nil {
		t.Error(err)
	}
	if err := s.Delete("greeting.wav"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("deleted twice: %v", err)
	}
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}

// What else is in a file is dropped, and a size left open means the rest.
func TestSaveKeepsTheSamplesOnly(t *testing.T) {
	s, _ := open(t)
	b := file(1, 1, Rate, 16, 8000)
	list := append([]byte("LIST\x05\x00\x00\x00abcde\x00"), b[36:]...)
	b = append(b[:36:36], list...)
	binary.LittleEndian.PutUint32(b[36+14+4:], 0xffffffff)
	if err := s.Save("a.wav", b); err != nil {
		t.Fatal(err)
	}
	f, err := s.Audio("a.wav")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	got, _ := io.ReadAll(f)
	if !bytes.Equal(got, file(1, 1, Rate, 16, 8000)) {
		t.Errorf("%d bytes", len(got))
	}
}

func TestSaveRefuses(t *testing.T) {
	s, dir := open(t)
	good := file(1, 1, Rate, 16, 8000)
	for _, name := range []string{"", "a.mp3", ".wav", "../a.wav", "a/b.wav", "ä.wav", "a b.wav", ".new-x.wav", "-a.wav"} {
		if err := s.Save(name, good); !errors.Is(err, ErrInvalid) {
			t.Errorf("name %q: %v", name, err)
		}
	}
	for what, b := range map[string][]byte{
		"nothing":   nil,
		"no WAV":    []byte("ID3 this is an mp3, more or less, and long enough"),
		"cut":       good[:30],
		"no format": append([]byte("RIFF\x00\x00\x00\x00WAVE"), good[36:]...),
		"stereo":    file(1, 2, Rate, 16, 8000),
		"rate":      file(1, 1, 44100, 16, 80000),
		"8 bit":     file(1, 1, Rate, 8, 8000),
		"a-law":     file(6, 1, Rate, 8, 8000),
		"no rate":   file(1, 1, 0, 16, 8000),
		"empty":     file(1, 1, Rate, 16, 0),
		"too long":  file(1, 1, Rate, 16, (5*60+1)*Rate*2),
	} {
		if err := s.Save("a.wav", b); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", what, err)
		}
	}
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}

func TestReadOnly(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes everywhere")
	}
	s, dir := open(t)
	good := file(1, 1, Rate, 16, 8000)
	if err := s.Save("a.wav", good); err != nil || s.ReadOnly() != nil {
		t.Fatal(err, s.ReadOnly())
	}
	os.Chmod(dir, 0o555)
	defer os.Chmod(dir, 0o755)
	if err := s.ReadOnly(); !errors.Is(err, ErrReadOnly) {
		t.Errorf("read-only: %v", err)
	}
	if err := s.Save("a.wav", good); !errors.Is(err, ErrReadOnly) {
		t.Errorf("save: %v", err)
	}
	if err := s.Delete("a.wav"); !errors.Is(err, ErrReadOnly) {
		t.Errorf("delete: %v", err)
	}
	if l := s.List(nil); len(l) != 1 || !l[0].Own {
		t.Errorf("%+v", l)
	}
}

// A link out of the directory is not followed.
func TestStaysInside(t *testing.T) {
	s, dir := open(t)
	out := filepath.Join(t.TempDir(), "secret.wav")
	os.WriteFile(out, file(1, 1, Rate, 16, 8000), 0o644)
	if err := os.Symlink(out, filepath.Join(dir, "link.wav")); err != nil {
		t.Skip(err)
	}
	for _, name := range []string{"link.wav", "../secret.wav", out} {
		if _, err := s.Audio(name); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if l := s.List(nil); len(l) != 0 {
		t.Errorf("%+v", l)
	}
}

func TestManifest(t *testing.T) {
	if (*Store)(nil).Manifest() != nil {
		t.Error("no directory, but a list")
	}
	s, dir := open(t)
	if m := s.Manifest(); m == nil || len(m) != 0 {
		t.Errorf("empty: %#v", m)
	}
	put := func(name, text string) {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, []byte(text), 0o644)); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range []string{"b.wav", "a/c.wav", ".hidden.wav", ".git/x.wav", "readme.txt", "new\nline.wav"} {
		put(n, "abc")
	}
	if err := os.Symlink("/etc/hosts", filepath.Join(dir, "out.wav")); err != nil {
		t.Fatal(err)
	}
	const abc = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
	want := []proto.SoundFile{{File: "a/c.wav", SHA256: abc, Bytes: 3}, {File: "b.wav", SHA256: abc, Bytes: 3}}
	if m := s.Manifest(); !slices.Equal(m, want) {
		t.Errorf("%+v", m)
	}
	put("b.wav", "other")
	if m := s.Manifest(); len(m) != 2 || m[1].SHA256 == abc || m[1].Bytes != 5 {
		t.Errorf("after a change: %+v", m)
	}
}
