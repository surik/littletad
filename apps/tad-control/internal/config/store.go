// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"

	"littletad/tad-control/internal/proto"
)

// Mask stands for a password in a node's configuration shown on the page;
// saved back, it keeps the password the file has.
const Mask = "********"

// ErrReadOnly: the file cannot be written here.
var ErrReadOnly = errors.New("read-only")

// Store is the accounts file and the scenario files it names, read again
// after every change made through it. Only those and the scenarios next to it
// can be read or written.
type Store struct {
	path string
	mu   sync.Mutex // serializes changes
	cur  sync.Mutex
	file *File
}

// Open loads the accounts file at path.
func Open(path string) (*Store, error) {
	f, err := Load(path)
	if err != nil {
		return nil, err
	}
	return &Store{path: path, file: f}, nil
}

// Create makes the accounts file at path if there is none: node id without
// accounts, and the ready-made answering machine next to it, for the first
// account made on the page. It reports whether it did.
func Create(path, id string) (bool, error) {
	if err := checkNodeID(id); err != nil {
		return false, err
	}
	if _, err := os.Lstat(path); err == nil || !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	s := &Store{path: path}
	if _, err := os.Lstat(filepath.Join(filepath.Dir(path), "voicemail.json")); errors.Is(err, os.ErrNotExist) {
		if _, _, err := s.AddScenario(NewScenario{Name: "Voicemail", Kind: "voicemail"}); err != nil {
			return false, err
		}
	}
	b, err := json.MarshalIndent(File{
		DialAllow: []string{},
		Nodes:     map[string]NodeFile{id: {Accounts: []proto.Account{}}},
	}, "", "  ")
	if err != nil {
		return false, err
	}
	return true, WriteFile(path, append(b, '\n'))
}

// File is the configuration as loaded now.
func (s *Store) File() *File {
	s.cur.Lock()
	defer s.cur.Unlock()
	return s.file
}

func (s *Store) set(f *File) {
	s.cur.Lock()
	s.file = f
	s.cur.Unlock()
}

// Change is a saved change that can be taken back: Undo writes the old
// contents again and reloads them.
type Change struct {
	s    *Store
	path string
	old  []byte
	f    *File

	added string // a scenario file written with it

	Unused bool // a scenario no account has: nothing new for the nodes
}

// Undo restores the file as it was before the change.
func (c *Change) Undo() error {
	c.s.mu.Lock()
	defer c.s.mu.Unlock()
	if err := WriteFile(c.path, c.old); err != nil {
		return err
	}
	c.s.set(c.f)
	if c.added != "" {
		return os.Remove(c.added)
	}
	return nil
}

// Scenario returns a scenario file (ScenarioFiles), and whether
// it cannot be written here (nil when it can).
func (s *Store) Scenario(path string) ([]byte, error, error) {
	if !s.names(path) && !s.own(path) {
		return nil, nil, os.ErrNotExist
	}
	b, err := os.ReadFile(path)
	return b, Writable(path), err
}

// SetScenario checks a scenario (CheckScenario) and writes it in place of
// the file at path, one of ScenarioFiles; then the accounts file is loaded
// again.
func (s *Store) SetScenario(path string, b []byte) (*Change, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.names(path) && !s.own(path) {
		return nil, os.ErrNotExist
	}
	if err := CheckScenario(b); err != nil {
		return nil, err
	}
	if err := Writable(path); err != nil {
		return nil, err
	}
	old, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if err := WriteFile(path, b); err != nil {
		return nil, err
	}
	prev := s.File()
	f, err := Load(s.path)
	if err != nil {
		WriteFile(path, old)
		return nil, err
	}
	s.set(f)
	return &Change{s: s, path: path, old: old, f: prev, Unused: !s.names(path)}, nil
}

// Node returns the part of the accounts file for node id as written, with
// the passwords replaced by Mask, and whether the file cannot be written
// here.
func (s *Store) Node(id string) ([]byte, error, error) {
	b, err := os.ReadFile(s.path)
	if err != nil {
		return nil, nil, err
	}
	f, err := decode(s.path, b)
	if err != nil {
		return nil, nil, err
	}
	n, ok := f.Nodes[id]
	if !ok {
		return nil, nil, os.ErrNotExist
	}
	n.TokenSHA256 = "" // SetNode keeps it
	for i := range n.Accounts {
		if n.Accounts[i].Password != "" {
			n.Accounts[i].Password = Mask
		}
	}
	out, err := json.MarshalIndent(n, "", "  ")
	return append(out, '\n'), Writable(s.path), err
}

// SetNode replaces the part of the accounts file for node id. A password
// given as Mask is the one the account has in the file, unless its server is
// another one now. The node's token stays as it is.
func (s *Store) SetNode(id string, b []byte) (*Change, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var n NodeFile
	if err := dec.Decode(&n); err != nil {
		return nil, err
	}
	return s.change(id, func(was *NodeFile) error {
		for i := range n.Accounts {
			a := &n.Accounts[i]
			if a.Password != Mask {
				continue
			}
			a.Password = ""
			for _, o := range was.Accounts {
				if o.Account != a.Account {
					continue
				}
				if o.Password != "" && (o.Registrar != a.Registrar || o.OutboundProxy != a.OutboundProxy) {
					return fmt.Errorf("account %q: %w", a.Account, errMoved)
				}
				a.Password = o.Password
			}
			if a.Password == "" {
				return fmt.Errorf("account %q: %s is the password of an account the file has; give the password", a.Account, Mask)
			}
		}
		n.TokenSHA256 = was.TokenSHA256
		*was = n
		return nil
	})
}

// change has edit change the part of the accounts file for node id.
func (s *Store) change(id string, edit func(*NodeFile) error) (*Change, error) {
	return s.changeFile(func(f *File) error {
		n, ok := f.Nodes[id]
		if !ok {
			return os.ErrNotExist
		}
		if err := edit(&n); err != nil {
			return err
		}
		f.Nodes[id] = n
		return nil
	})
}

// changeFile has edit change the accounts file. The new file is checked as
// Load checks it before it is written.
func (s *Store) changeFile(edit func(*File) error) (*Change, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := Writable(s.path); err != nil {
		return nil, err
	}
	old, err := os.ReadFile(s.path)
	if err != nil {
		return nil, err
	}
	f, err := decode(s.path, old)
	if err != nil {
		return nil, err
	}
	if err := edit(f); err != nil {
		return nil, err
	}
	if f.DialAllow == nil {
		f.DialAllow = []string{} // as Load reads a file without it
	}
	out, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return nil, err
	}
	out = append(out, '\n')
	loaded, err := parse(s.path, out)
	if err != nil {
		return nil, err
	}
	if err := WriteFile(s.path, out); err != nil {
		return nil, err
	}
	prev := s.File()
	s.set(loaded)
	return &Change{s: s, path: s.path, old: old, f: prev}, nil
}

// names says whether path is a scenario file the accounts file names.
func (s *Store) names(path string) bool {
	for _, n := range s.File().Nodes {
		for _, a := range n.Accounts {
			if a.ScenarioFile == path {
				return true
			}
			for _, l := range a.Lines {
				if l.ScenarioFile == path {
					return true
				}
			}
		}
	}
	return false
}

// CheckScenario is a first check of a scenario (docs/scenario.md); the
// node checks it fully when it gets it: a JSON object with a start block,
// blocks that have a type, and every "next" naming a block.
func CheckScenario(b []byte) error {
	var sc struct {
		Start  string                     `json:"start"`
		Blocks map[string]json.RawMessage `json:"blocks"`
	}
	if err := json.Unmarshal(b, &sc); err != nil {
		return err
	}
	if len(sc.Blocks) == 0 {
		return errors.New("blocks: none")
	}
	if _, ok := sc.Blocks[sc.Start]; !ok {
		return fmt.Errorf("start %q: no such block", sc.Start)
	}
	for id, raw := range sc.Blocks {
		var b struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(raw, &b) != nil || b.Type == "" {
			return fmt.Errorf("block %q: an object with a type", id)
		}
		var v any
		json.Unmarshal(raw, &v)
		if err := nexts(v, sc.Blocks); err != nil {
			return fmt.Errorf("block %q: %w", id, err)
		}
	}
	return nil
}

// nexts checks every "next" in a block, at any depth.
func nexts(v any, blocks map[string]json.RawMessage) error {
	switch v := v.(type) {
	case map[string]any:
		for k, x := range v {
			if s, ok := x.(string); ok && k == "next" {
				if _, ok := blocks[s]; !ok {
					return fmt.Errorf("next %q: no such block", s)
				}
				continue
			}
			if err := nexts(x, blocks); err != nil {
				return err
			}
		}
	case []any:
		for _, x := range v {
			if err := nexts(x, blocks); err != nil {
				return err
			}
		}
	}
	return nil
}

// Writable says why path cannot be replaced here (a new file in its
// directory, renamed over it), nil if it can. There need not be one yet.
func Writable(path string) error {
	const w = 2 // W_OK
	if syscall.Access(filepath.Dir(path), w) != nil {
		return fmt.Errorf("%w: cannot write in %s", ErrReadOnly, filepath.Dir(path))
	}
	if err := syscall.Access(path, w); err != nil && err != syscall.ENOENT {
		return fmt.Errorf("%w: cannot write %s", ErrReadOnly, path)
	}
	return nil
}

// WriteFile replaces path with b: a new file next to it, with the same
// mode, renamed over it, so a reader never sees half a file.
func WriteFile(path string, b []byte) error {
	mode := os.FileMode(0o600)
	if st, err := os.Stat(path); err == nil {
		mode = st.Mode().Perm()
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
