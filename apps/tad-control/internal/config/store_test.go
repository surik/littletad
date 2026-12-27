// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const menu = `{"format": 1, "start": "a", "blocks": {"a": {"type": "hangup"}}}`

func store(t *testing.T) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	write(t, dir, "menu.json", menu)
	p := write(t, dir, "accounts.json", `{"nodes": {
	  "n": {"accounts": [
	    {"account": "trunk", "user": "u", "domain": "x", "registrar": "sip:x",
	     "password": "secret", "scenario": "menu.json"}]},
	  "m": {"accounts": [{"account": "local", "user": "l", "domain": "x"}]}}}`)
	os.Chmod(p, 0o600)
	s, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	return s, dir
}

// Only the scenario files the accounts file names can be read and written;
// a change is checked, loaded, and can be taken back.
func TestStoreScenario(t *testing.T) {
	s, dir := store(t)
	file := filepath.Join(dir, "menu.json")
	b, ro, err := s.Scenario(file)
	if err != nil || ro != nil || string(b) != menu {
		t.Fatalf("read: %q, %v, %v", b, ro, err)
	}
	if _, _, err := s.Scenario(filepath.Join(dir, "accounts.json")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the accounts file read as a scenario: %v", err)
	}
	if _, err := s.SetScenario("/etc/passwd", []byte(menu)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a file not named written: %v", err)
	}

	for text, want := range map[string]string{
		`{"start": "a", "blocks": {"a": {"type": "hangup"}}`:                            "unexpected end",
		`{"start": "x", "blocks": {"a": {"type": "hangup"}}}`:                           `start "x": no such block`,
		`{"start": "a", "blocks": {"a": {"next": "a"}}}`:                                "with a type",
		`{"start": "a", "blocks": {"a": {"type": "menu", "options": [{"next": "z"}]}}}`: `next "z": no such block`,
		`{"start": "a", "blocks": {}}`:                                                  "blocks: none",
	} {
		if _, err := s.SetScenario(file, []byte(text)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", text, err, want)
		}
	}

	next := `{"format": 1, "start": "b", "blocks": {"b": {"type": "hangup"}}}`
	c, err := s.SetScenario(file, []byte(next))
	if err != nil {
		t.Fatal(err)
	}
	acc, _, _ := s.File().For("n")
	if !strings.Contains(string(acc[0].Scenario), `"start":"b"`) {
		t.Errorf("not loaded again: %s", acc[0].Scenario)
	}
	if err := c.Undo(); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(file); string(b) != menu {
		t.Errorf("undo left %s", b)
	}
	if acc, _, _ := s.File().For("n"); !strings.Contains(string(acc[0].Scenario), `"start":"a"`) {
		t.Errorf("undo did not reload: %s", acc[0].Scenario)
	}
}

// A node's part shows passwords as Mask; saved back, Mask keeps them.
func TestStoreNode(t *testing.T) {
	s, dir := store(t)
	p := filepath.Join(dir, "accounts.json")
	b, ro, err := s.Node("n")
	if err != nil || ro != nil {
		t.Fatal(err, ro)
	}
	if strings.Contains(string(b), "secret") || !strings.Contains(string(b), Mask) ||
		!strings.Contains(string(b), `"scenario": "menu.json"`) {
		t.Fatalf("node part: %s", b)
	}
	if _, _, err := s.Node("none"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("unknown node: %v", err)
	}

	edited := strings.Replace(string(b), `"domain": "x"`, `"domain": "y"`, 1)
	if _, err := s.SetNode("n", []byte(edited)); err != nil {
		t.Fatal(err)
	}
	f, _ := Load(p)
	acc, _, _ := f.For("n")
	if acc[0].Domain != "y" || acc[0].Password != "secret" {
		t.Errorf("saved: %+v", acc[0])
	}
	if b, _ := os.ReadFile(p); !strings.Contains(string(b), `"dial_allow": []`) {
		t.Errorf("dial_allow not written: %s", b)
	}
	if other, _, _ := f.For("m"); len(other) != 1 {
		t.Errorf("the other node lost its accounts: %+v", other)
	}
	if st, _ := os.Stat(p); st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", st.Mode().Perm())
	}

	for text, want := range map[string]string{
		`{"accounts": [{"account": "new", "user": "u", "domain": "x", "password": "` + Mask + `"}]}`: "give the password",
		`{"accounts": [{"account": "a", "user": "u"}]}`:                                              "account, user and domain are required",
		`{"accounts": [], "extra": 1}`:                                                               "unknown field",
		`{"accounts": [{"account": "a", "user": "u", "domain": "x", "scenario": "no.json"}]}`:        "no.json",
	} {
		if _, err := s.SetNode("n", []byte(text)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", text, err, want)
		}
	}
	if f, _ := Load(p); f.Nodes["n"].Accounts[0].Domain != "y" {
		t.Error("a refused change was written")
	}
}

func TestStoreReadOnly(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes anywhere")
	}
	s, dir := store(t)
	os.Chmod(dir, 0o500)
	defer os.Chmod(dir, 0o700)
	if _, ro, _ := s.Scenario(filepath.Join(dir, "menu.json")); ro == nil {
		t.Error("read-only not reported")
	}
	if _, err := s.SetScenario(filepath.Join(dir, "menu.json"), []byte(menu)); !errors.Is(err, ErrReadOnly) {
		t.Errorf("write in a read-only directory: %v", err)
	}
}

// From nothing to an account on the page: Create, then the form.
func TestCreate(t *testing.T) {
	p := filepath.Join(t.TempDir(), "accounts.json")
	if _, err := Create(p, "no such/id"); err == nil {
		t.Fatal("took a bad node id")
	}
	if made, err := Create(p, "home"); err != nil || !made {
		t.Fatal(made, err)
	}
	s, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	if ids := s.File().NodeIDs(); len(ids) != 1 || ids[0] != "home" {
		t.Fatal(ids)
	}
	if got := s.Scenarios(); len(got) != 1 || got[0] != "voicemail.json" {
		t.Fatal(got)
	}
	if _, err := s.SetAccount("home", "", Form{Preset: Speedport, Account: "home", User: "**71", Login: "nutzer-1",
		Password: "x", Server: "192.168.2.1", Scenario: "voicemail.json"}); err != nil {
		t.Fatal(err)
	}
	// the next start leaves the file as it is
	was, _ := os.ReadFile(p)
	if made, err := Create(p, "other"); err != nil || made {
		t.Fatal(made, err)
	}
	if now, _ := os.ReadFile(p); string(now) != string(was) {
		t.Fatal("changed the file")
	}
	// a folder that cannot be written is an error, not an empty start
	if _, err := Create(filepath.Join(t.TempDir(), "missing", "accounts.json"), "home"); err == nil {
		t.Fatal("no error")
	}
}
