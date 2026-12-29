// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"littletad/tad-control/internal/proto"
)

// Presets of the page's account form: what a provider's accounts have in
// common is filled in here, the rest is asked for.
const (
	Speedport = "speedport" // an IP phone of a Telekom Speedport router
	Easybell  = "easybell"
	Other     = "other"
)

const speedportDomain = "speedport.ip"

// Form is a SIP account as the page's form has it.
type Form struct {
	Preset  string `json:"preset"`
	Account string `json:"account"` // its name; not changed later
	User    string `json:"user"`
	// Login is what it registers with if that is not User; for a Speedport
	// the user name the router gave, with or without "@speedport.ip".
	Login    string `json:"login"`
	Password string `json:"password,omitempty"` // never read back
	Server   string `json:"server"`             // the registrar: host or host:port
	Domain   string `json:"domain"`             // "": the server
	TCP      bool   `json:"tcp"`
	// Number is called by those who reach the account. The account answers
	// it and its user: some providers send one, some the other.
	Number string `json:"number"`
	// Public is what people call if the user is an internal number: the
	// router forwards from it. Only shown, and put into invitations.
	Public   string `json:"public"`
	Scenario string `json:"scenario"` // file name; "": as it is (inline, or none)
	// Advanced: lines the form cannot show; Number and Scenario are not used.
	Advanced bool `json:"advanced"`
}

var (
	reName   = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	reUser   = regexp.MustCompile(`^[A-Za-z0-9._*#+-]{1,64}$`)
	reLogin  = regexp.MustCompile(`^[A-Za-z0-9._*#+@-]{1,128}$`)
	reHost   = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?$`)
	reServer = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?(:[0-9]{1,5})?$`)
	reE164   = regexp.MustCompile(`^\+[1-9][0-9]{5,14}$`)
	reDigits = regexp.MustCompile(`^\+?[0-9]+$`)
)

// formOf shows a (as the file has it, scenarios by name) in the form.
func formOf(a proto.Account) Form {
	f := Form{Account: a.Account, User: a.User, Login: a.AuthUser, Server: serverOf(a.Registrar),
		Domain: a.Domain, TCP: a.Transport == "tcp", Public: a.PublicNumber}
	if f.Login == f.User {
		f.Login = ""
	}
	host, _, _ := strings.Cut(f.Server, ":")
	if f.Domain == host {
		f.Domain = ""
	}
	switch {
	case a.Domain == speedportDomain && !f.TCP && strings.HasSuffix(f.Login, "@"+speedportDomain):
		f.Preset, f.Domain = Speedport, ""
		f.Login = strings.TrimSuffix(f.Login, "@"+speedportDomain)
	case strings.HasSuffix(host, ".easybell.de") && f.Domain == "" && f.Login == "" && !f.TCP:
		f.Preset = Easybell
	default:
		f.Preset = Other
	}
	scenario := a.Scenario
	if len(a.Lines) == 1 && len(a.Lines[0].Prefixes) == 0 && !a.Lines[0].Any {
		scenario = a.Lines[0].Scenario
		for _, n := range a.Lines[0].Numbers {
			if canon(a.CountryCode, n) == canon(a.CountryCode, a.User) {
				continue
			}
			f.Advanced = f.Advanced || f.Number != ""
			f.Number = n
		}
		if n := a.Lines[0].Numbers; f.Number == "" && len(n) > 0 && reE164.MatchString(canon(a.CountryCode, n[0])) {
			f.Number = n[0] // the user is the number
		}
	} else {
		f.Advanced = len(a.Lines) > 0
	}
	if f.Advanced {
		f.Number = ""
		return f
	}
	json.Unmarshal(scenario, &f.Scenario) // an inline one leaves it empty
	return f
}

// apply puts the form into a, the account as it is in the file (zero for a
// new one). What the form does not show stays, and so does what it shows
// but was not changed.
func (f Form) apply(a *proto.Account) error {
	isNew := a.Account == ""
	was := Form{}
	if !isNew {
		was = formOf(*a)
		f.Preset, f.Account, f.Advanced = was.Preset, was.Account, was.Advanced
	}
	for _, s := range []*string{&f.Account, &f.User, &f.Login, &f.Server, &f.Domain, &f.Number, &f.Public} {
		*s = strings.TrimSpace(*s)
	}
	f.Server = strings.TrimPrefix(f.Server, "sip:")
	host, _, _ := strings.Cut(f.Server, ":")
	domain := f.Domain
	switch f.Preset {
	case Speedport:
		domain, f.TCP = speedportDomain, false
		if f.Login == "" {
			return errors.New("user name: the one the router gave the phone")
		}
		if !strings.Contains(f.Login, "@") {
			f.Login += "@" + speedportDomain
		}
	case Easybell:
		domain, f.Login, f.TCP = "", "", false
	case Other:
	default:
		return fmt.Errorf("preset %q: %s, %s or %s", f.Preset, Speedport, Easybell, Other)
	}
	if domain == "" {
		domain = host
	}
	switch {
	case !reName.MatchString(f.Account):
		return errors.New("name: letters, digits, - _ and . only")
	case !reServer.MatchString(f.Server):
		return errors.New("server: a name or an address, as sip.example.org or 192.168.1.1")
	case !reHost.MatchString(domain):
		return errors.New("domain: a name, as example.org")
	case !reUser.MatchString(f.User):
		return errors.New("user: letters, digits and . _ - * # + only, without the @ and what follows it")
	case f.Login != "" && !reLogin.MatchString(f.Login):
		return errors.New("login name: letters, digits and . _ - * # + @ only")
	}

	moved := f.Server != was.Server
	switch {
	case f.Password != "":
		a.Password = f.Password
	case isNew:
		return errors.New("the password is missing")
	case moved && a.Password != "":
		return errMoved
	}
	if moved {
		a.Registrar = "sip:" + f.Server
	}
	if isNew {
		a.Account, a.ExpiresS = f.Account, 600
	}
	a.User, a.Domain, a.AuthUser = f.User, domain, f.Login
	if a.AuthUser == "" {
		a.AuthUser = f.User
	}
	if f.TCP != was.TCP || isNew {
		a.Transport = map[bool]string{false: "udp", true: "tcp"}[f.TCP]
	}
	if f.Preset == Speedport { // the others have Number
		a.PublicNumber = f.Public
		if cc := a.CountryCode; f.Public != "" {
			if cc == "" {
				cc = "49" // it is Telekom's
			}
			n := canon(cc, f.Public)
			if !reE164.MatchString(n) {
				return errors.New("public number: with the area code, as +49 30 1234567")
			}
			if canon(a.CountryCode, f.Public) != n {
				a.PublicNumber = n
			}
		}
	}
	if f.Advanced {
		return nil
	}
	return f.answers(a, was, isNew)
}

// answers sets what a answers and with which scenario: its user, or its
// user and a number, which takes a line.
func (f Form) answers(a *proto.Account, was Form, isNew bool) error {
	line := proto.Line{Line: "main", Scenario: a.Scenario, Driver: a.Driver}
	if len(a.Lines) == 1 {
		line = a.Lines[0]
	}
	switch {
	case f.Scenario != "":
		line.Scenario, _ = json.Marshal(f.Scenario)
	case isNew || was.Scenario != "":
		return errors.New("choose the scenario that answers")
	}
	if isNew && f.Preset == Easybell {
		a.CountryCode = "49"
	}
	if f.Number == "" {
		a.Lines, a.Scenario, a.Driver = nil, line.Scenario, line.Driver
		return nil
	}
	n := canon(a.CountryCode, f.Number)
	if !reE164.MatchString(n) {
		return errors.New("number: with the country code, as +49 30 1234567")
	}
	if a.CountryCode == "" || f.Number != was.Number {
		a.CountryCode = countryCode(n)
	}
	line.Numbers = []string{f.Number}
	if canon(a.CountryCode, f.User) != n {
		line.Numbers = append(line.Numbers, f.User)
	}
	a.Lines, a.Scenario, a.Driver = []proto.Line{line}, nil, ""
	return nil
}

// errMoved: whoever can use the page must not be able to have a login they
// cannot read sent to a server of theirs.
var errMoved = errors.New("the server is another one: enter the password again")

// serverOf is host or host:port of a registrar URI.
func serverOf(uri string) string {
	s := strings.TrimPrefix(uri, "sip:")
	if i := strings.IndexAny(s, ";?"); i >= 0 {
		s = s[:i]
	}
	return s
}

// canon makes a number canonical as the nodes do (docs/SPEC.md, N2); what is
// not a number stays as it is, in lower case.
func canon(cc, s string) string {
	n := strings.NewReplacer(" ", "", "-", "", "/", "", ".", "", "(", "", ")", "").Replace(s)
	switch {
	case !reDigits.MatchString(n):
		return strings.ToLower(s)
	case strings.HasPrefix(n, "+"):
	case strings.HasPrefix(n, "00"):
		n = "+" + n[2:]
	case cc != "" && strings.HasPrefix(n, "0"):
		n = "+" + cc + n[1:]
	case cc != "" && strings.HasPrefix(n, cc) && len(n) >= len(cc)+6:
		n = "+" + n
	}
	return n
}

// twoDigits are the country codes of two digits. Those that begin with 1 or
// 7 have one, all others three.
const twoDigits = " 20 27 30 31 32 33 34 36 39 40 41 43 44 45 46 47 48 49 51 52 53 54 55 56 57 58" +
	" 60 61 62 63 64 65 66 81 82 84 86 90 91 92 93 94 95 98 "

// countryCode of a number as +4930….
func countryCode(n string) string {
	n = n[1:]
	switch {
	case n[0] == '1' || n[0] == '7':
		return n[:1]
	case strings.Contains(twoDigits, " "+n[:2]+" "):
		return n[:2]
	}
	return n[:3]
}

// AccountForm returns account name of node id for the form, without its
// password.
func (s *Store) AccountForm(id, name string) (Form, error) {
	b, err := os.ReadFile(s.path)
	if err != nil {
		return Form{}, err
	}
	f, err := decode(s.path, b)
	if err != nil {
		return Form{}, err
	}
	for _, a := range f.Nodes[id].Accounts {
		if a.Account == name {
			return formOf(a), nil
		}
	}
	return Form{}, os.ErrNotExist
}

// SetAccount adds the account of the form to node id, or changes account
// name if that is not empty.
func (s *Store) SetAccount(id, name string, form Form) (*Change, error) {
	return s.change(id, func(n *NodeFile) error {
		at := slices.IndexFunc(n.Accounts, func(a proto.Account) bool { return a.Account == name })
		if name == "" {
			form.Account = strings.TrimSpace(form.Account)
			if slices.ContainsFunc(n.Accounts, func(a proto.Account) bool { return a.Account == form.Account }) {
				return fmt.Errorf("name: there is an account %s already", form.Account)
			}
			n.Accounts = append(n.Accounts, proto.Account{})
			at = len(n.Accounts) - 1
		} else if at < 0 {
			return os.ErrNotExist
		}
		a := &n.Accounts[at]
		was := formOf(*a).Scenario
		if form.Scenario != "" && form.Scenario != was && !slices.Contains(s.Scenarios(), form.Scenario) {
			return fmt.Errorf("scenario %q: no such file", form.Scenario)
		}
		return form.apply(a)
	})
}

// DeleteAccount takes account name from node id.
func (s *Store) DeleteAccount(id, name string) (*Change, error) {
	return s.change(id, func(n *NodeFile) error {
		at := slices.IndexFunc(n.Accounts, func(a proto.Account) bool { return a.Account == name })
		if at < 0 {
			return os.ErrNotExist
		}
		n.Accounts = slices.Delete(n.Accounts, at, at+1)
		return nil
	})
}

// Scenarios are the names of the scenario files next to the accounts file.
func (s *Store) Scenarios() []string {
	files, _ := filepath.Glob(filepath.Join(filepath.Dir(s.path), "*.json"))
	out := []string{}
	for _, p := range files {
		name := filepath.Base(p)
		if name == filepath.Base(s.path) || strings.HasPrefix(name, ".") {
			continue
		}
		if b, err := os.ReadFile(p); err == nil && CheckScenario(b) == nil {
			out = append(out, name)
		}
	}
	return out
}

// Writable says why the accounts file cannot be changed here, nil if it can.
func (s *Store) Writable() error { return Writable(s.path) }
