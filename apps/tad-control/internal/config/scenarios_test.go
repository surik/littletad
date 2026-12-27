// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"littletad/tad-control/internal/sounds"
)

const tiny = `{"start":"a","blocks":{"a":{"type":"message","files":["hello.wav"]}}}`

func scenarioStore(t *testing.T) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	for name, text := range map[string]string{
		"accounts.json": `{"nodes":{"n":{"accounts":[{"account":"home","user":"u","domain":"d.example","scenario":"used.json"}]}}}`,
		"used.json":     tiny,
		"other.json":    `{"x":1}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s, err := Open(filepath.Join(dir, "accounts.json"))
	if err != nil {
		t.Fatal(err)
	}
	return s, dir
}

func TestReadyScenarios(t *testing.T) {
	s, dir := scenarioStore(t)
	for _, n := range []NewScenario{
		{Kind: "voicemail", Name: `Mum "and" dad`},
		{Kind: "conference", Name: "Familie Müller", PIN: "567890"},
		{Kind: "hours", Name: "Hours", Open: "9-12, 13:00–17:30", Zone: "Europe/Berlin"},
		{Kind: "menu", Name: "Меню", PIN: "4711"},
	} {
		file, err := s.AddScenario(n)
		if err != nil {
			t.Fatalf("%s: %v", n.Kind, err)
		}
		b, _ := os.ReadFile(filepath.Join(dir, file))
		var doc struct {
			Name   string
			Blocks map[string]struct {
				Type, Room string
				Digits     int
				Accept     []string
				Week       map[string][]string
			}
		}
		if err := json.Unmarshal(b, &doc); err != nil || doc.Name != n.Name || strings.Contains(string(b), "@") {
			t.Errorf("%s: %v\n%s", file, err, b)
		}
		for _, bl := range doc.Blocks {
			if bl.Type == "dial" || bl.Type == "transfer" {
				t.Errorf("%s calls somebody", n.Kind)
			}
			if bl.Type == "input" && (bl.Digits != len(n.PIN) || !slices.Equal(bl.Accept, []string{n.PIN})) {
				t.Errorf("%s: PIN %+v", n.Kind, bl)
			}
			if bl.Type == "room" && bl.Room+".json" != file {
				t.Errorf("%s: room %q", file, bl.Room)
			}
			if bl.Type == "hours" && (len(bl.Week) != 5 || !slices.Equal(bl.Week["fri"], []string{"09:00-12:00", "13:00-17:30"})) {
				t.Errorf("hours: %v", bl.Week)
			}
		}
		for _, f := range (ScenarioFile{Doc: b}).Sounds() {
			if !slices.Contains(sounds.Prompts, f) {
				t.Errorf("%s plays %s, which is no ready prompt", n.Kind, f)
			}
		}
	}
	for _, name := range []string{"mum-and-dad.json", "familie-mueller.json", "hours.json", "scenario.json"} {
		if !slices.Contains(s.Scenarios(), name) {
			t.Errorf("no %s: %v", name, s.Scenarios())
		}
	}
	for want, n := range map[string]NewScenario{
		"PIN":           {Kind: "conference", Name: "x", PIN: "12"},
		"name":          {Kind: "voicemail", Name: " "},
		"open":          {Kind: "hours", Name: "x", Open: "17:00-09:00", Zone: "UTC"},
		"as 09:00":      {Kind: "hours", Name: "x", Open: "always", Zone: "UTC"},
		"time zone":     {Kind: "hours", Name: "x", Open: "9-17", Zone: "Local"},
		"choose":        {Kind: "../accounts", Name: "x"},
		"no such block": {Name: "x", Document: `{"start":"b","blocks":{"a":{"type":"hangup"}}}`},
	} {
		if _, err := s.AddScenario(n); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%+v: %v, want %q", n, err, want)
		}
	}
}

func TestScenarioFiles(t *testing.T) {
	s, dir := scenarioStore(t)
	add := func(name, want string) {
		t.Helper()
		if got, err := s.AddScenario(NewScenario{Name: name, Document: "\ufeff" + tiny}); err != nil || got != want {
			t.Errorf("%q: %q, %v; want %q", name, got, err, want)
		}
	}
	add("used", "used-2.json")
	add("Used.json", "used-3.json")
	add("mail", "mail-2.json") // the control plane's own
	add("../../etc/passwd", "etc-passwd.json")
	if b, _ := os.ReadFile(filepath.Join(dir, "used-2.json")); string(b) != tiny {
		t.Errorf("changed: %q", b)
	}
	files := s.ScenarioFiles()
	if len(files) != 5 {
		t.Fatalf("%+v", files)
	}
	var used ScenarioFile
	for _, f := range files {
		if f.Base == "used.json" {
			used = f
		}
	}
	if !slices.Equal(used.Accounts, []string{"home"}) || !slices.Equal(used.Sounds(), []string{"hello.wav"}) || used.Name != "used" {
		t.Errorf("%+v", used)
	}
	if u := s.File().Sounds(files)["hello.wav"]; len(u) != 5 {
		t.Errorf("played in %v", u)
	}

	// one that no account has can be read and changed too
	spare := filepath.Join(dir, "used-2.json")
	if _, ro, err := s.Scenario(spare); ro != nil || err != nil {
		t.Errorf("read: %v, %v", ro, err)
	}
	if c, err := s.SetScenario(spare, []byte(tiny+"\n")); err != nil || !c.Unused {
		t.Errorf("save: %+v, %v", c, err)
	}
	if c, err := s.SetScenario(used.File, []byte(tiny+"\n")); err != nil || c.Unused {
		t.Errorf("save: %+v, %v", c, err)
	}
	for _, p := range []string{"other.json", "accounts.json", "gone.json", "../used.json"} {
		p = dir + "/" + p
		if _, _, err := s.Scenario(p); !os.IsNotExist(err) {
			t.Errorf("read %s: %v", p, err)
		}
		if err := s.DeleteScenario(p); !os.IsNotExist(err) {
			t.Errorf("delete %s: %v", p, err)
		}
	}

	if err := s.DeleteScenario(used.File); err == nil || !strings.Contains(err.Error(), "home answers with it") {
		t.Errorf("delete a used one: %v", err)
	}
	if err := s.DeleteScenario(spare); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(spare); err == nil {
		t.Error("still there")
	}
}
