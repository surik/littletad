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

	"littletad/tad-control/internal/proto"
)

func write(t *testing.T, dir, name, text string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// Scenarios come inline or from a file next to the accounts file.
func TestLoad(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "menu.json", `{"format": 1, "start": "a",
	  "blocks": {"a": {"type": "hangup"}}}`)
	p := write(t, dir, "accounts.json", `{"nodes": {"n": {"accounts": [
	  {"account": "m", "user": "menu", "domain": "x", "scenario": "menu.json"},
	  {"account": "i", "user": "inline", "domain": "x",
	   "scenario": {"format": 1, "start": "b", "blocks": {"b": {"type": "hangup"}}}},
	  {"account": "c", "user": "cp", "domain": "x"}]}}}`)
	f, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	acc, _, _ := f.For("n")
	if got := string(acc[0].Scenario); !strings.HasPrefix(got, `{"format":1,"start":"a"`) {
		t.Errorf("file scenario: %s", got)
	}
	if acc[0].ScenarioName != "menu" || acc[1].ScenarioName != "" {
		t.Errorf("scenario names %q, %q", acc[0].ScenarioName, acc[1].ScenarioName)
	}
	if !strings.Contains(string(acc[1].Scenario), `"start": "b"`) {
		t.Errorf("inline scenario: %s", acc[1].Scenario)
	}
	if acc[2].Scenario != nil || f.DialAllow == nil {
		t.Errorf("no scenario %s, dial_allow %v", acc[2].Scenario, f.DialAllow)
	}
}

func TestLoadErrors(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "bad.json", `{"format": 1,`)
	for text, want := range map[string]string{
		`{"nodes": {"n": {"accounts": [{"account": "a", "user": "u"}]}}}`:                                        "nodes.n.accounts[0]: account, user and domain are required",
		`{"nodes": {"n": {"accounts": [{"account": "a", "user": "u", "domain": "d", "scenario": "no.json"}]}}}`:  "nodes.n.accounts[0].scenario",
		`{"nodes": {"n": {"accounts": [{"account": "a", "user": "u", "domain": "d", "scenario": "bad.json"}]}}}`: "not JSON",
		`{"numbers": {}}`:  "unknown field",
		`{"accounts": []}`: "unknown field",
		`{"nodes": {"n": {"accounts": [{"account": "a", "user": "u", "domain": "d"},
		               {"account": "a", "user": "v", "domain": "d"}]}}}`: "duplicate",
	} {
		_, err := Load(write(t, dir, "accounts.json", text))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want %q", text, err, want)
		}
	}
}

// The accounts files of the demo and the compose stack load.
func TestDemo(t *testing.T) {
	for file, nodes := range map[string][]string{
		"../../../demo/accounts.json":                      {"demo"},
		"../../../deploy/all-in-one/accounts.json":         {"speedport"},
		"../../../deploy/all-in-one/accounts.example.json": {"speedport"},
	} {
		if _, err := os.Stat(file); err != nil {
			t.Skip("demo/ not here (image build)")
		}
		f, err := Load(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range nodes {
			if acc, _, _ := f.For(n); len(acc) == 0 {
				t.Errorf("%s: no accounts for node %s", file, n)
			}
		}
	}
}

// Each node gets its own accounts; one that is not listed gets none.
func TestPerNodeAccounts(t *testing.T) {
	dir := t.TempDir()
	p := write(t, dir, "accounts.json", `{
	  "dial_allow": ["^sip:"], "dtmf_methods": ["rfc4733"],
	  "nodes": {
	    "a": {"accounts": [{"account": "a1", "user": "u1", "domain": "x"}]},
	    "b": {"dial_allow": [], "dtmf_methods": ["info"],
	          "accounts": [{"account": "a1", "user": "u1", "domain": "x"}]}}}`)
	f, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	acc, da, dtmf := f.For("a")
	if len(acc) != 1 || acc[0].Account != "a1" || len(da) != 1 || dtmf[0] != "rfc4733" {
		t.Errorf("a: %v %v %v", acc, da, dtmf)
	}
	acc, da, dtmf = f.For("b")
	if len(acc) != 1 || len(da) != 0 || dtmf[0] != "info" {
		t.Errorf("b: %v %v %v", acc, da, dtmf)
	}
	if acc, _, _ := f.For("other"); len(acc) != 0 {
		t.Errorf("other: %v", acc)
	}
}

// allow_from reaches the node as written: an empty list must not turn into
// "from anywhere" on the way.
func TestAllowFrom(t *testing.T) {
	for in, want := range map[string]string{
		``:                        ``,
		`, "allow_from": null`:    ``,
		`, "allow_from": []`:      `"allow_from":[]`,
		`, "allow_from": ["any"]`: `"allow_from":["any"]`,
		`, "allow_from": ["registrar", "192.0.2.0/24"]`: `"allow_from":["registrar","192.0.2.0/24"]`,
	} {
		p := write(t, t.TempDir(), "accounts.json",
			`{"nodes": {"a": {"accounts": [{"account": "a", "user": "u", "domain": "x"`+in+`}]}}}`)
		f, err := Load(p)
		if err != nil {
			t.Fatal(err)
		}
		acc, _, _ := f.For("a")
		b, err := json.Marshal(acc[0])
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(string(b), "allow_from"); got != (want != "") || !strings.Contains(string(b), want) {
			t.Errorf("%s: sent %s", in, b)
		}
	}
}

func TestMailboxes(t *testing.T) {
	f := &File{Nodes: map[string]NodeFile{"home": {Accounts: []proto.Account{{
		Scenario: json.RawMessage(`{"blocks":{"a":{"type":"record"},"b":{"type":"record","mailbox":"sales"},"c":{"type":"menu","mailbox":"no"}}}`),
		Lines:    []proto.Line{{Scenario: json.RawMessage(`{"blocks":{"a":{"type":"record","mailbox":"alice"}}}`)}, {}}}}}}}
	if got := f.Mailboxes(); !slices.Equal(got, []string{"alice", "main", "sales"}) {
		t.Error(got)
	}
}
