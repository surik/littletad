// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

// Package sounds keeps the owner's own sound files: the directory the nodes
// look in first when a scenario plays a file (node.sounds_dir,
// docs/scenario.md 4). A file here replaces the one of the same name that
// came with the node; a node reads it anew for every call.
package sounds

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"littletad/tad-control/internal/proto"
)

// What Save takes: what a telephone line carries, so that every node can
// play every file, also several of them one after another.
const (
	Rate        = 8000
	MaxDuration = 5 * time.Minute
	minDuration = 200 * time.Millisecond
	// MaxBytes is a file of MaxDuration, with room for its header.
	MaxBytes = int64(MaxDuration/time.Second)*Rate*2 + 1<<16
)

var (
	// ErrReadOnly: the directory cannot be written here.
	ErrReadOnly = errors.New("read-only")
	// ErrInvalid: the name or the file is not one Save takes.
	ErrInvalid = errors.New("invalid")
)

// Sound is one file, or a name a scenario plays without a file here.
type Sound struct {
	Name       string   `json:"name"`
	Own        bool     `json:"own"` // the file is here
	DurationMS int64    `json:"duration_ms,omitempty"`
	Changed    int64    `json:"changed,omitempty"` // unix, ms
	Uses       []string `json:"uses,omitempty"`    // the scenarios' blocks that play it
	Editable   bool     `json:"editable"`          // a name Save takes
	Unknown    bool     `json:"unknown,omitempty"` // neither here nor a ready prompt
}

// Prompts are the ready prompts (demo/make-sounds.sh), which the node image
// has. What other files a node has is not known here.
var Prompts = []string{
	"after_hours.wav", "bot.wav", "bye.wav", "closed.wav", "enter_pin.wav",
	"greeting.wav", "holiday.wav", "joined.wav", "mailbox_full.wav", "menu.wav",
	"open.wav", "pin_wrong.wav", "room_full.wav", "room_recorded.wav", "short_menu.wav",
	"thanks.wav", "wait_host.wav", "welcome.wav", "wrong.wav",
}

// Unknown are those of names that are neither here nor ready prompts.
func (s *Store) Unknown(names []string) []string {
	var out []string
	if s == nil {
		return nil
	}
	for _, n := range names {
		if _, ok := s.stat(n); !ok && !slices.Contains(Prompts, n) {
			out = append(out, n)
		}
	}
	return out
}

// Duration is the length of the file, 0 if it cannot be told.
func (s Sound) Duration() time.Duration { return time.Duration(s.DurationMS) * time.Millisecond }

// ChangedAt is when the file was put here.
func (s Sound) ChangedAt() time.Time { return time.UnixMilli(s.Changed) }

// Store is the directory. A nil Store has no sounds.
type Store struct {
	root *os.Root
	dir  string

	mu   sync.Mutex
	sums map[string]sum // for Manifest, by name
}

// sum is the checksum of a file as it was with that size and time.
type sum struct {
	size int64
	mod  time.Time
	hex  string
}

// Open opens dir. Names cannot lead out of it.
func Open(dir string) (*Store, error) {
	r, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	return &Store{root: r, dir: dir}, nil
}

var fileName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_-]{0,59}\.wav$`)

// ReadOnly says why nothing can be saved here, nil if it can.
func (s *Store) ReadOnly() error {
	const w = 2 // W_OK
	if syscall.Access(s.dir, w) != nil {
		return fmt.Errorf("%w: cannot write in %s", ErrReadOnly, s.dir)
	}
	return nil
}

// List returns the files here and the names the scenarios play (uses: who
// plays each), by name.
func (s *Store) List(uses map[string][]string) []Sound {
	if s == nil {
		return nil
	}
	var out []Sound
	entries, _ := fs.ReadDir(s.root.FS(), ".")
	seen := map[string]bool{}
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") || !strings.HasSuffix(name, ".wav") {
			continue
		}
		if snd, ok := s.stat(name); ok {
			snd.Uses = uses[name]
			seen[name] = true
			out = append(out, snd)
		}
	}
	for name, u := range uses {
		if seen[name] {
			continue
		}
		snd, ok := s.stat(name) // in a directory of its own, perhaps
		if !ok {
			snd = Sound{Name: name, Editable: fileName.MatchString(name), Unknown: !slices.Contains(Prompts, name)}
		}
		snd.Uses = u
		out = append(out, snd)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (s *Store) stat(name string) (Sound, bool) {
	f, err := s.root.Open(name)
	if err != nil {
		return Sound{}, false
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return Sound{}, false
	}
	snd := Sound{Name: name, Own: true, Changed: st.ModTime().UnixMilli(), Editable: fileName.MatchString(name)}
	if w, err := readHeader(f, st.Size()); err == nil {
		snd.DurationMS = w.duration().Milliseconds()
	}
	return snd, true
}

// What a node loads at most: node.configure is one message.
const (
	manifestMax = 1000
	fileMax     = 100 << 20
)

// Manifest are the files here with their checksums, by name, for the nodes
// that do not see the directory. It is not nil if there is a Store.
func (s *Store) Manifest() []proto.SoundFile {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []proto.SoundFile{}
	sums := map[string]sum{}
	_ = fs.WalkDir(s.root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // one that cannot be read does not keep the others
		}
		if name != "." && !transferable(name) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() || !strings.HasSuffix(name, ".wav") {
			return nil
		}
		st, err := s.root.Stat(name)
		if err != nil || !st.Mode().IsRegular() {
			return nil
		}
		if st.Size() > fileMax || len(out) == manifestMax {
			return nil
		}
		c, ok := s.sums[name]
		if !ok || c.size != st.Size() || !c.mod.Equal(st.ModTime()) {
			h, err := s.checksum(name)
			if err != nil {
				return nil
			}
			c = sum{st.Size(), st.ModTime(), h}
		}
		sums[name] = c
		out = append(out, proto.SoundFile{File: name, SHA256: c.hex, Bytes: c.size})
		return nil
	})
	s.sums = sums
	return out
}

// transferable: the node takes the name (files_name_ok there).
func transferable(name string) bool {
	if len(name) > 200 {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if part == "" || part[0] == '.' {
			return false
		}
	}
	return !strings.ContainsFunc(name, func(r rune) bool { return r < 0x20 || r == 0x7f || r == '\\' })
}

func (s *Store) checksum(name string) (string, error) {
	f, err := s.root.Open(name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Audio opens a file to be played; the caller closes it.
func (s *Store) Audio(name string) (*os.File, error) {
	if s == nil || !strings.HasSuffix(name, ".wav") {
		return nil, fs.ErrNotExist
	}
	f, err := s.root.Open(name)
	if err != nil {
		return nil, fs.ErrNotExist
	}
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		f.Close()
		return nil, fs.ErrNotExist
	}
	return f, nil
}

// Save checks a WAV file and puts it here as name, in place of the one there
// may be. Only the samples are kept, not what else is in the file. It is a
// new file renamed over the old one: a call that plays the old one goes on.
func (s *Store) Save(name string, b []byte) error {
	if s == nil {
		return fs.ErrNotExist
	}
	if !fileName.MatchString(name) {
		return fmt.Errorf("%w name: letters without accents, digits, _ and -, at most 60, and .wav", ErrInvalid)
	}
	r := bytes.NewReader(b)
	w, err := readHeader(r, int64(len(b)))
	if err != nil {
		return fmt.Errorf("%w file: %w", ErrInvalid, err)
	}
	if w.format != 1 || w.channels != 1 || w.rate != Rate || w.bits != 16 {
		return fmt.Errorf("%w file: %s; needed is PCM, 16 bit, mono, %d Hz", ErrInvalid, w, Rate)
	}
	switch d := w.duration(); {
	case d < minDuration:
		return fmt.Errorf("%w file: there is nothing in it", ErrInvalid)
	case d > MaxDuration:
		return fmt.Errorf("%w file: longer than %d minutes", ErrInvalid, MaxDuration/time.Minute)
	}
	if err := s.ReadOnly(); err != nil {
		return err
	}
	data := b[w.start : w.start+w.size&^1]
	tmp := ".new-" + rand.Text()
	f, err := s.root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer s.root.Remove(tmp)
	_, err = f.Write(append(header(len(data)), data...))
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return s.root.Rename(tmp, name)
}

// Delete removes a file; the node's own of the same name, if it has one, is
// played again.
func (s *Store) Delete(name string) error {
	if s == nil || !fileName.MatchString(name) {
		return fs.ErrNotExist
	}
	if _, err := s.root.Stat(name); err != nil {
		return fs.ErrNotExist
	}
	if err := s.ReadOnly(); err != nil {
		return err
	}
	return s.root.Remove(name)
}

// wav is what the header of a WAV file says, and where its samples are.
type wav struct {
	format, channels, bits int
	rate                   int
	start, size            int64
}

func (w wav) String() string {
	kind := "not PCM"
	if w.format == 1 {
		kind = "PCM"
	}
	return fmt.Sprintf("it is %s, %d bit, %d channel(s), %d Hz", kind, w.bits, w.channels, w.rate)
}

func (w wav) duration() time.Duration {
	perSecond := int64(w.rate) * int64(w.channels) * int64(w.bits) / 8
	if perSecond <= 0 {
		return 0
	}
	return time.Duration(float64(w.size) / float64(perSecond) * float64(time.Second))
}

var errNoWAV = errors.New("not a WAV file")

// readHeader finds the format and the samples in a file of the given size.
// A size of the samples beyond its end (a program that wrote to a pipe) means
// up to the end.
func readHeader(r io.ReadSeeker, size int64) (wav, error) {
	var w wav
	var riff [12]byte
	if _, err := io.ReadFull(r, riff[:]); err != nil || string(riff[:4]) != "RIFF" || string(riff[8:]) != "WAVE" {
		return w, errNoWAV
	}
	for at := int64(12); ; {
		var h [8]byte
		if _, err := io.ReadFull(r, h[:]); err != nil {
			return w, errNoWAV
		}
		at += 8
		n := int64(binary.LittleEndian.Uint32(h[4:]))
		switch string(h[:4]) {
		case "fmt ":
			var f [40]byte
			if n < 16 || at+n > size {
				return w, errNoWAV
			}
			if _, err := io.ReadFull(r, f[:min(n, 40)]); err != nil {
				return w, errNoWAV
			}
			w.format = int(binary.LittleEndian.Uint16(f[0:]))
			w.channels = int(binary.LittleEndian.Uint16(f[2:]))
			w.rate = int(binary.LittleEndian.Uint32(f[4:]))
			w.bits = int(binary.LittleEndian.Uint16(f[14:]))
			if w.format == 0xfffe && n >= 26 { // extensible: the format is in the first bytes of its GUID
				w.format = int(binary.LittleEndian.Uint16(f[24:]))
			}
		case "data":
			if w.rate == 0 {
				return w, errNoWAV
			}
			w.start, w.size = at, min(n, size-at)
			return w, nil
		}
		at += n + n&1
		if at >= size {
			return w, errNoWAV
		}
		if _, err := r.Seek(at, io.SeekStart); err != nil {
			return w, err
		}
	}
}

// header is that of a file with n bytes of samples in the one format here.
func header(n int) []byte {
	var b bytes.Buffer
	le := func(v any) { binary.Write(&b, binary.LittleEndian, v) }
	b.WriteString("RIFF")
	le(uint32(36 + n))
	b.WriteString("WAVEfmt ")
	le(uint32(16))
	le(uint16(1)) // PCM
	le(uint16(1)) // mono
	le(uint32(Rate))
	le(uint32(Rate * 2))
	le(uint16(2))
	le(uint16(16))
	b.WriteString("data")
	le(uint32(n))
	return b.Bytes()
}
