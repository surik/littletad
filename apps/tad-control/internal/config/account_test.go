// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"littletad/tad-control/internal/proto"
)

func inFile(t *testing.T, dir, node, name string) proto.Account {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "accounts.json"))
	if err != nil {
		t.Fatal(err)
	}
	f, err := decode("accounts.json", b)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range f.Nodes[node].Accounts {
		if a.Account == name {
			return a
		}
	}
	t.Fatalf("no account %s in %s", name, b)
	return proto.Account{}
}

// What the form adds to the file for each provider, and that it reads back.
func TestAccountForm(t *testing.T) {
	s, dir := store(t)
	for _, tc := range []struct {
		form Form
		want string
	}{
		{Form{Preset: Speedport, Account: "sp", User: "**71", Login: "nutzer-1", Password: "p1", Server: "192.168.2.1", Scenario: "menu.json"},
			`{"account":"sp","user":"**71","domain":"speedport.ip","registrar":"sip:192.168.2.1","auth_user":"nutzer-1@speedport.ip","password":"p1","transport":"udp","expires_s":600,"scenario":"menu.json"}`},
		{Form{Preset: Speedport, Account: "public", User: "**72", Login: "nutzer-2", Password: "p1", Server: "192.168.2.1", Scenario: "menu.json", Public: "+49 30 23125101"},
			`{"account":"public","user":"**72","domain":"speedport.ip","registrar":"sip:192.168.2.1","auth_user":"nutzer-2@speedport.ip","password":"p1","transport":"udp","expires_s":600,"scenario":"menu.json","public_number":"+49 30 23125101"}`},
		{Form{Preset: Easybell, Account: "eb", User: "K0000000T1", Password: "p2", Server: "sip.easybell.de", Number: "+49 30 23125100", Scenario: "menu.json"},
			`{"account":"eb","user":"K0000000T1","domain":"sip.easybell.de","registrar":"sip:sip.easybell.de","auth_user":"K0000000T1","password":"p2","transport":"udp","expires_s":600,"country_code":"49","lines":[{"line":"main","numbers":["+49 30 23125100","K0000000T1"],"scenario":"menu.json"}]}`},
		{Form{Preset: Easybell, Account: "user-mode", User: "K0000001T1", Password: "p", Server: "voip.easybell.de", Scenario: "menu.json"},
			`{"account":"user-mode","user":"K0000001T1","domain":"voip.easybell.de","registrar":"sip:voip.easybell.de","auth_user":"K0000001T1","password":"p","transport":"udp","expires_s":600,"scenario":"menu.json","country_code":"49"}`},
		{Form{Preset: Easybell, Account: "national", User: "004930231252", Password: "p", Server: "voip.easybell.de", Number: "030 231252", Scenario: "menu.json"},
			`{"account":"national","user":"004930231252","domain":"voip.easybell.de","registrar":"sip:voip.easybell.de","auth_user":"004930231252","password":"p","transport":"udp","expires_s":600,"country_code":"49","lines":[{"line":"main","numbers":["030 231252"],"scenario":"menu.json"}]}`},
		{Form{Preset: Other, Account: "ot", User: "123e0", Login: "me", Password: "p3", Server: "sip.example.org:5070", Domain: "example.org", TCP: true, Number: "+420 212 345 678", Scenario: "menu.json"},
			`{"account":"ot","user":"123e0","domain":"example.org","registrar":"sip:sip.example.org:5070","auth_user":"me","password":"p3","transport":"tcp","expires_s":600,"country_code":"420","lines":[{"line":"main","numbers":["+420 212 345 678","123e0"],"scenario":"menu.json"}]}`},
	} {
		if _, err := s.SetAccount("n", "", tc.form); err != nil {
			t.Fatalf("%s: %v", tc.form.Account, err)
		}
		if b, _ := json.Marshal(inFile(t, dir, "n", tc.form.Account)); string(b) != tc.want {
			t.Errorf("%s:\n got %s\nwant %s", tc.form.Account, b, tc.want)
		}
		want := tc.form
		want.Password = ""
		if got, err := s.AccountForm("n", tc.form.Account); err != nil || got != want {
			t.Errorf("%s read back: %+v, %v", tc.form.Account, got, err)
		}
		// saved unchanged, nothing changes
		if _, err := s.SetAccount("n", tc.form.Account, want); err != nil {
			t.Errorf("%s saved again: %v", tc.form.Account, err)
		}
		if b, _ := json.Marshal(inFile(t, dir, "n", tc.form.Account)); string(b) != tc.want {
			t.Errorf("%s saved again:\n got %s\nwant %s", tc.form.Account, b, tc.want)
		}
	}
	if got := s.Scenarios(); len(got) != 1 || got[0] != "menu.json" {
		t.Errorf("scenarios: %v", got)
	}
	if a := inFile(t, dir, "m", "local"); a.User != "l" {
		t.Errorf("the other node: %+v", a)
	}
}

func TestAccountFormErrors(t *testing.T) {
	s, dir := store(t)
	p := filepath.Join(dir, "accounts.json")
	before, _ := os.ReadFile(p)
	good := Form{Preset: Other, Account: "a", User: "u", Password: "p", Server: "x.org", Scenario: "menu.json"}
	for want, f := range map[string]func(*Form){
		"password is missing":       func(f *Form) { f.Password = "" },
		"an account trunk already":  func(f *Form) { f.Account = "trunk" },
		"name: letters":             func(f *Form) { f.Account = "a b" },
		"server: a name":            func(f *Form) { f.Server = "x.org;transport=tls" },
		"domain: a name":            func(f *Form) { f.Domain = "x>" },
		"user: letters":             func(f *Form) { f.User = "u@x.org" },
		"number: with the country":  func(f *Form) { f.Number = "030 1234567" },
		"choose the scenario":       func(f *Form) { f.Scenario = "" },
		"no such file":              func(f *Form) { f.Scenario = "../accounts.json" },
		"preset":                    func(f *Form) { f.Preset = "fritz" },
		"user name: the one the ro": func(f *Form) { f.Preset = Speedport },
	} {
		form := good
		f(&form)
		if _, err := s.SetAccount("n", "", form); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v, want %q", err, want)
		}
	}
	if _, err := s.SetAccount("n", "none", good); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("no such account: %v", err)
	}
	if _, err := s.SetAccount("none", "", good); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("no such node: %v", err)
	}
	if after, _ := os.ReadFile(p); string(after) != string(before) {
		t.Errorf("a refused form changed the file: %s", after)
	}
}

// An edit keeps what the form does not show, and the password as long as
// it goes to the same server.
func TestAccountEdit(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "menu.json", menu)
	write(t, dir, "other.json", menu)
	p := write(t, dir, "accounts.json", `{"nodes": {"n": {"dial_allow": ["^x"], "accounts": [
	  {"account": "one", "user": "u", "domain": "x.org", "registrar": "sip:x.org;lr", "password": "secret", "expires_s": 120,
	   "allow_from": ["registrar"], "driver": "node", "scenario": "menu.json"},
	  {"account": "many", "user": "k", "domain": "x.org", "registrar": "sip:x.org", "password": "secret", "country_code": "49",
	   "lines": [{"line": "a", "numbers": ["+4930111111"], "scenario": "menu.json"}, {"line": "b", "any": true, "scenario": "menu.json"}]},
	  {"account": "inline", "user": "i", "domain": "x.org", "registrar": "sip:x.org", "password": "secret", "scenario": `+menu+`}]}}}`)
	s, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	edit := func(name string, f func(*Form)) error {
		form, err := s.AccountForm("n", name)
		if err != nil {
			t.Fatal(err)
		}
		if form.Password != "" {
			t.Error("the password was read back")
		}
		f(&form)
		_, err = s.SetAccount("n", name, form)
		return err
	}
	if err := edit("one", func(f *Form) { f.Number, f.Scenario = "+49 30 1111112", "other.json" }); err != nil {
		t.Fatal(err)
	}
	a := inFile(t, dir, "n", "one")
	if a.Registrar != "sip:x.org;lr" || a.Password != "secret" || a.ExpiresS != 120 || len(a.AllowFrom) != 1 ||
		a.Driver != "" || len(a.Lines) != 1 || a.Lines[0].Driver != "node" || string(a.Lines[0].Scenario) != `"other.json"` || a.Scenario != nil {
		t.Errorf("a number added: %+v", a)
	}
	if err := edit("one", func(f *Form) { f.Number = "" }); err != nil {
		t.Fatal(err)
	}
	if a = inFile(t, dir, "n", "one"); a.Lines != nil || a.Driver != "node" || string(a.Scenario) != `"other.json"` {
		t.Errorf("the number taken away: %+v", a)
	}
	if err := edit("one", func(f *Form) { f.Server = "evil.example" }); !errors.Is(err, errMoved) {
		t.Errorf("the password went to another server: %v", err)
	}
	if err := edit("one", func(f *Form) { f.Server, f.Password = "y.org", "new" }); err != nil {
		t.Fatal(err)
	}
	if a = inFile(t, dir, "n", "one"); a.Registrar != "sip:y.org" || a.Password != "new" || a.Domain != "x.org" && a.Domain != "y.org" {
		t.Errorf("another server: %+v", a)
	}
	// lines the form cannot show stay
	if err := edit("many", func(f *Form) {
		if !f.Advanced {
			t.Error("many: not advanced")
		}
		f.Password = "new"
	}); err != nil {
		t.Fatal(err)
	}
	if a = inFile(t, dir, "n", "many"); len(a.Lines) != 2 || !a.Lines[1].Any || a.Password != "new" {
		t.Errorf("many: %+v", a)
	}
	if err := edit("inline", func(f *Form) { f.User = "j" }); err != nil {
		t.Fatal(err)
	}
	if a = inFile(t, dir, "n", "inline"); !strings.Contains(string(a.Scenario), "hangup") || a.User != "j" {
		t.Errorf("inline: %+v", a)
	}

	// Config: the same rule for a password it cannot show
	b, _, _ := s.Node("n")
	moved := strings.Replace(string(b), `"registrar": "sip:y.org"`, `"registrar": "sip:evil.example"`, 1)
	if _, err := s.SetNode("n", []byte(moved)); !errors.Is(err, errMoved) {
		t.Errorf("Config sent the password to another server: %v", err)
	}

	c, err := s.DeleteAccount("n", "many")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AccountForm("n", "many"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("deleted: %v", err)
	}
	if err := c.Undo(); err != nil {
		t.Fatal(err)
	}
	inFile(t, dir, "n", "many")
	if _, err := s.DeleteAccount("n", "none"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("no such account: %v", err)
	}
	if f, _ := Load(p); len(f.Nodes["n"].DialAllow) != 1 {
		t.Error("dial_allow lost")
	}
}

// The number people call is Telekom's, so it may be written without the
// country code; it is taken away again, and stays with other presets.
func TestPublicNumber(t *testing.T) {
	s, dir := store(t)
	f := Form{Preset: Speedport, Account: "sp", User: "**71", Login: "x", Password: "p", Server: "192.168.2.1", Scenario: "menu.json", Public: "030 23125101"}
	if _, err := s.SetAccount("n", "", f); err != nil {
		t.Fatal(err)
	}
	if a := inFile(t, dir, "n", "sp"); a.PublicNumber != "+493023125101" || a.CountryCode != "" || a.Lines != nil {
		t.Errorf("in the file: %+v", a)
	}
	f.Password, f.Public = "", "**71"
	if _, err := s.SetAccount("n", "sp", f); err == nil || !strings.Contains(err.Error(), "public number") {
		t.Errorf("an internal one: %v", err)
	}
	f.Public = ""
	if _, err := s.SetAccount("n", "sp", f); err != nil || inFile(t, dir, "n", "sp").PublicNumber != "" {
		t.Errorf("taken away: %v", err)
	}
	for acc, want := range map[string]string{
		`"public_number":"**71"`: "country code",
		`"public_number":"+493023125101","lines":[{"numbers":["1"]},{"numbers":["2"]}]`: "several lines",
		`"public_number":"+493023125101"`:                                               "",
	} {
		_, err := parse(s.path, []byte(`{"nodes":{"n":{"accounts":[{"account":"a","user":"u","domain":"d",`+acc+`}]}}}`))
		if (want == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", acc, err, want)
		}
	}
}
