// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

package config

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"littletad/tad-control/internal/proto"
)

// Ready-made scenarios. "@...@" is filled in from a NewScenario. They play
// only prompts of demo/make-sounds.sh, and call nobody: whom a call may go to
// (dial_allow) is not set on the page.
//
//go:embed ready/*.json
var ready embed.FS

// ScenarioFile is a scenario next to the accounts file, or one an account
// has from elsewhere.
type ScenarioFile struct {
	File     string          `json:"file"` // its path, as Scenario takes it
	Name     string          `json:"name"` // the one in it, or else the file's
	Base     string          `json:"base"` // the file's name
	Accounts []string        `json:"accounts,omitempty"`
	Doc      json.RawMessage `json:"-"`
}

// Sounds are the files it plays, by name.
func (f ScenarioFile) Sounds() []string {
	var v any
	json.Unmarshal(f.Doc, &v)
	var out []string
	played(v, func(name string) {
		if !slices.Contains(out, name) {
			out = append(out, name)
		}
	})
	slices.Sort(out)
	return out
}

// ScenarioFiles lists the scenarios, by name.
func (s *Store) ScenarioFiles() []ScenarioFile {
	uses := s.File().uses()
	paths := []string{}
	for _, name := range s.Scenarios() {
		paths = append(paths, filepath.Join(filepath.Dir(s.path), name))
	}
	for p := range uses {
		if !slices.Contains(paths, p) {
			paths = append(paths, p)
		}
	}
	var out []ScenarioFile
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		f := ScenarioFile{File: p, Base: filepath.Base(p), Accounts: uses[p], Doc: b}
		var doc struct {
			Name string `json:"name"`
		}
		json.Unmarshal(b, &doc)
		if f.Name = doc.Name; f.Name == "" {
			f.Name = strings.TrimSuffix(f.Base, ".json")
		}
		out = append(out, f)
	}
	slices.SortFunc(out, func(a, b ScenarioFile) int {
		if c := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); c != 0 {
			return c
		}
		return strings.Compare(a.File, b.File)
	})
	return out
}

// uses says which accounts answer with a scenario file, by its path.
func (f *File) uses() map[string][]string {
	out := map[string][]string{}
	add := func(path, account string) {
		if path != "" && !slices.Contains(out[path], account) {
			out[path] = append(out[path], account)
		}
	}
	for _, n := range f.Nodes {
		for _, a := range n.Accounts {
			add(a.ScenarioFile, a.Account)
			for _, l := range a.Lines {
				add(l.ScenarioFile, a.Account)
			}
		}
	}
	for _, accounts := range out {
		slices.Sort(accounts)
	}
	return out
}

// own says whether path is a scenario next to the accounts file.
func (s *Store) own(path string) bool {
	return filepath.Dir(path) == filepath.Dir(s.path) && slices.Contains(s.Scenarios(), filepath.Base(path))
}

// ScenariosWritable says why no scenario can be added here, nil if one can.
func (s *Store) ScenariosWritable() error {
	return Writable(filepath.Join(filepath.Dir(s.path), "new.json"))
}

// NewScenario is a scenario to add: a document, or a ready-made one of Kind.
type NewScenario struct {
	Name     string `json:"name"`
	Document string `json:"document,omitempty"` // kept as it is
	Kind     string `json:"kind,omitempty"`     // voicemail, conference, hours, menu
	PIN      string `json:"pin,omitempty"`      // conference, menu: of a room to make for it
	Open     string `json:"open,omitempty"`     // hours: "09:00-12:00, 13:00-17:00"
	Zone     string `json:"zone,omitempty"`     // hours: Europe/Berlin
}

// AddScenario writes a new scenario file next to the accounts file, under a
// name made of n.Name that no file has, and returns that. No account answers
// with it yet, so the nodes hear of it only when one is set to it.
//
// A ready-made one with a conference asks for the PIN of a room (SetRoom).
// With n.PIN a room is made, too: the Change, nil without one, is for the
// nodes, and its Undo takes the scenario back as well.
func (s *Store) AddScenario(n NewScenario) (string, *Change, error) {
	var room *Change
	if n.Document == "" && (n.Kind == "conference" || n.Kind == "menu") {
		if strings.TrimSpace(n.PIN) == "" {
			if len(s.Rooms()) == 0 {
				return "", nil, errors.New("there is no room yet: give the PIN of the first one")
			}
		} else {
			var err error
			if room, err = s.SetRoom("", proto.Room{Name: n.room(), PIN: n.PIN}); err != nil {
				return "", nil, err
			}
		}
	}
	file, err := s.addScenario(n)
	if err != nil {
		if room != nil {
			err = errors.Join(err, room.Undo())
		}
		return "", nil, err
	}
	if room != nil {
		room.added = filepath.Join(filepath.Dir(s.path), file)
	}
	return file, room, nil
}

// room is the name of the room made with it.
func (n NewScenario) room() string {
	name := []rune(strings.TrimSpace(n.Name))
	if n.Kind == "menu" {
		return "Conference"
	}
	return strings.TrimSpace(string(name[:min(len(name), 40)]))
}

func (s *Store) addScenario(n NewScenario) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ScenariosWritable(); err != nil {
		return "", err
	}
	n.Name = strings.TrimSpace(n.Name)
	if n.Name == "" {
		return "", errors.New("the name is missing")
	}
	if utf8.RuneCountInString(n.Name) > 60 || strings.ContainsFunc(n.Name, unicode.IsControl) {
		return "", errors.New("name: 60 characters at most, on one line")
	}
	base := s.free(fileStem(n.Name))
	doc := []byte(strings.TrimPrefix(n.Document, "\ufeff"))
	if n.Document == "" {
		var err error
		if doc, err = n.fill(); err != nil {
			return "", err
		}
	}
	if err := CheckScenario(doc); err != nil {
		return "", fmt.Errorf("not a scenario: %w", err)
	}
	return base + ".json", WriteFile(filepath.Join(filepath.Dir(s.path), base+".json"), doc)
}

// DeleteScenario deletes a scenario file that no account uses.
func (s *Store) DeleteScenario(path string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.own(path) {
		return os.ErrNotExist
	}
	f, err := Load(s.path) // as it is now, whoever changed it
	if err != nil {
		return err
	}
	if in := append(f.uses()[path], s.File().uses()[path]...); len(in) > 0 {
		return fmt.Errorf("the account %s answers with it: choose another scenario there first", in[0])
	}
	if err := Writable(path); err != nil {
		return err
	}
	return os.Remove(path)
}

// free is stem, or stem-2 and so on: no file there, nor one of the names the
// control plane or a node gives its own.
func (s *Store) free(stem string) string {
	own := []string{strings.TrimSuffix(filepath.Base(s.path), ".json"), "accounts", "mail", "node", "calls"}
	for i := 1; ; i++ {
		name := stem
		if i > 1 {
			name = fmt.Sprintf("%s-%d", stem, i)
		}
		if _, err := os.Lstat(filepath.Join(filepath.Dir(s.path), name+".json")); errors.Is(err, os.ErrNotExist) && !slices.Contains(own, name) {
			return name
		}
	}
}

var (
	notInFile = regexp.MustCompile(`[^a-z0-9_]+`)
	umlauts   = strings.NewReplacer("ä", "ae", "ö", "oe", "ü", "ue", "ß", "ss")
)

// fileStem makes a file name, or the id of a room, of a name.
func fileStem(name string) string {
	s := notInFile.ReplaceAllString(umlauts.Replace(strings.TrimSuffix(strings.ToLower(name), ".json")), "-")
	if len(s) > 40 {
		s = s[:40]
	}
	if s = strings.Trim(s, "-_"); s == "" {
		return "scenario"
	}
	return s
}

var pinForm = regexp.MustCompile(`^[0-9]{4,8}$`)

// fill makes the document of a ready-made scenario.
func (n NewScenario) fill() ([]byte, error) {
	var b []byte
	switch n.Kind {
	case "voicemail", "conference", "hours", "menu":
		b, _ = ready.ReadFile("ready/" + n.Kind + ".json")
	default:
		return nil, errors.New("choose a scenario or a file")
	}
	put := map[string]any{"NAME": n.Name}
	if n.Kind == "hours" {
		open, err := spans(n.Open)
		if err != nil {
			return nil, err
		}
		if _, err := time.LoadLocation(n.Zone); err != nil || n.Zone == "" || n.Zone == "Local" {
			return nil, fmt.Errorf("time zone %q: as Europe/Berlin", n.Zone)
		}
		put["OPEN"], put["ZONE"] = open, n.Zone
	}
	var pairs []string
	for k, v := range put {
		j, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		pairs = append(pairs, `"@`+k+`@"`, string(j))
	}
	return []byte(strings.NewReplacer(pairs...).Replace(string(b))), nil
}

var span = regexp.MustCompile(`^(\d{1,2})(?::(\d\d))?\s*[-–]\s*(\d{1,2})(?::(\d\d))?$`)

// spans reads "9-12, 13:00-17:30" as a scenario has it.
func spans(text string) ([]string, error) {
	var out []string
	for _, part := range strings.Split(text, ",") {
		m := span.FindStringSubmatch(strings.TrimSpace(part))
		if m == nil {
			return nil, fmt.Errorf("open %q: as 09:00-17:00, or 09:00-12:00, 13:00-17:00", text)
		}
		var t [4]int
		for i := range t {
			t[i], _ = strconv.Atoi(m[i+1]) // "" is 0
		}
		from, to := t[0]*60+t[1], t[2]*60+t[3]
		if t[1] > 59 || t[3] > 59 || from >= to || to > 24*60 {
			return nil, fmt.Errorf("open %q: from before to, on one day", strings.TrimSpace(part))
		}
		out = append(out, fmt.Sprintf("%02d:%02d-%02d:%02d", t[0], t[1], t[2], t[3]))
	}
	if len(out) > 8 {
		return nil, errors.New("open: 8 spans a day at most")
	}
	return out, nil
}
