// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

package config

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"littletad/tad-control/internal/proto"
)

func TestRooms(t *testing.T) {
	s, dir := store(t)
	set := func(id string, r proto.Room) error {
		t.Helper()
		_, err := s.SetRoom(id, r)
		return err
	}
	if err := set("", proto.Room{Name: " Family call ", PIN: "482915", ListenPIN: "904733", Max: 10}); err != nil {
		t.Fatal(err)
	}
	fam := s.Rooms()[0]
	if fam.Name != "Family call" || fam.Room == "" {
		t.Fatalf("%+v", fam)
	}
	if err := set("", proto.Room{Name: "Family-call", PIN: "730164"}); err != nil {
		t.Fatal(err)
	}
	if o := s.Rooms()[1]; o.Room == fam.Room {
		t.Errorf("two rooms %s", o.Room)
	}
	long := 3601
	for _, c := range []struct {
		id   string
		r    proto.Room
		want string
	}{
		{"", proto.Room{PIN: "5551"}, "a name"},
		{"", proto.Room{Name: strings.Repeat("ä", 41), PIN: "5571"}, "40 characters"},
		{"", proto.Room{Name: "FAMILY CALL", PIN: "5571"}, "already"},
		{"", proto.Room{Name: "x", PIN: "557"}, "4 to 8"},
		{"", proto.Room{Name: "x"}, "4 to 8"},
		{"", proto.Room{Name: "x", PIN: "5571", ListenPIN: "55a1"}, "4 to 8"},
		{"", proto.Room{Name: "x", PIN: "4444"}, "easy"},
		{"", proto.Room{Name: "x", PIN: "5571", ListenPIN: "8765"}, "easy"},
		{"", proto.Room{Name: "x", PIN: "5571", ListenPIN: "55712"}, "none may begin"},
		{"", proto.Room{Name: "x", PIN: "5571", HostPIN: "55712"}, "none may begin"},
		{"", proto.Room{Name: "x", PIN: "5571", HostPIN: "1234"}, "easy"},
		{"", proto.Room{Name: "x", PIN: "5571", HostPIN: "4829"}, "PIN of Family call"},
		{"", proto.Room{Name: "x", PIN: "5571", WaitForHost: true}, "give the host a PIN"},
		{"", proto.Room{Name: "x", PIN: "5571", EndAfterHost: new(int)}, "give the host a PIN"},
		{"", proto.Room{Name: "x", PIN: "5571", HostPIN: "6682", EndAfterHost: &long}, "3600"},
		{"", proto.Room{Name: "x", PIN: "4829"}, "PIN of Family call"},
		{"", proto.Room{Name: "x", PIN: "5571", ListenPIN: "90473388"}, "PIN of Family call"},
		{"", proto.Room{Name: "x", PIN: "5571", Max: -1}, "people"},
	} {
		err := set(c.id, c.r)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: %v, want %q", c.r, err, c.want)
		} else if c.r.PIN != "" && strings.Contains(err.Error(), c.r.PIN) {
			t.Errorf("the error has the PIN: %v", err)
		}
	}
	if err := set("nobody", proto.Room{Name: "x", PIN: "5571"}); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("no such room: %v", err)
	}

	// another name, the same id; and back
	c, err := s.SetRoom(fam.Room, proto.Room{Name: "Relatives", PIN: "482915"})
	if err != nil {
		t.Fatal(err)
	}
	if r, err := s.Room(fam.Room); err != nil || r.Name != "Relatives" || r.ListenPIN != "" {
		t.Errorf("%+v, %v", r, err)
	}
	if err := c.Undo(); err != nil {
		t.Fatal(err)
	}
	if r, _ := s.Room(fam.Room); r != fam {
		t.Errorf("after undo: %+v", r)
	}

	// a scenario that has the room by its id holds it
	write(t, dir, "menu.json", `{"start": "a", "blocks": {"a": {"type": "room", "room": "`+fam.Room+`"}}}`)
	s, err = Open(s.path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeleteRoom(fam.Room); err == nil || !strings.Contains(err.Error(), "menu") {
		t.Errorf("in use: %v", err)
	}
	if _, err := s.DeleteRoom(s.Rooms()[1].Room); err != nil || len(s.Rooms()) != 1 {
		t.Errorf("delete: %v, %v", err, s.Rooms())
	}

	// a PIN that is easy is the owner's choice in a file; two alike are an error
	for rooms, want := range map[string]string{
		`[{"room":"a","pin":"1234"}]`:                            "",
		`[{"room":"a","pin":"1234"},{"room":"b","pin":"12345"}]`: "PIN of a",
		`[{"room":"a","pin":"1234"},{"room":"a","pin":"5678"}]`:  "there are two",
		`[{"room":"a b","pin":"1234"}]`:                          "letters",
	} {
		_, err := parse(s.path, []byte(`{"nodes":{},"rooms":`+rooms+`}`))
		if (want == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", rooms, err, want)
		}
	}
}

func TestInvitation(t *testing.T) {
	const (
		byPIN = `{"start":"a","blocks":{"a":{"type":"answer","next":"r"},"r":{"type":"room","by_pin":true}}}`
		menu  = `{"start":"h","blocks":{
		  "h":{"type":"hours","open":"m","closed":"r"},
		  "m":{"type":"menu","options":[{"keys":"1","next":"m"},{"keys":"9%","next":"r"},{"keys":"2","next":"n"}]},
		  "n":{"type":"menu","options":[{"keys":"3","next":"r"}],"exhausted":"r"},
		  "r":{"type":"room","by_pin":true}}}`
		fixed = `{"start":"r","blocks":{"r":{"type":"room","room":"family"}}}`
		loop  = `{"start":"a","blocks":{"a":{"type":"message","next":"a"}}}`
	)
	acc := func(user, cc, sc string) proto.Account {
		return proto.Account{Account: user, User: user, CountryCode: cc, Scenario: []byte(sc)}
	}
	f := &File{Nodes: map[string]NodeFile{
		"a": {Accounts: []proto.Account{acc("+493012345678", "", byPIN), acc("K0000000T1", "", byPIN), acc("**71", "", loop)}},
		"b": {Accounts: []proto.Account{acc("03012345679", "49", menu), acc("**72", "49", fixed)}},
	}}
	fam := proto.Room{Room: "family", Name: "Family call", PIN: "482915", ListenPIN: "904733"}
	var got []string
	for _, w := range f.Ways("family") {
		got = append(got, w.Text(fam))
	}
	want := []string{
		"Family call\n+49 3012345678, PIN 482915\n\nOne tap: +493012345678,,482915\n\nOnly to listen: PIN 904733\nOne tap: +493012345678,,904733\n",
		"Family call\n+49 3012345679, then press 2, then press 3, PIN 482915\n\nOne tap: +493012345679,,2,,3,,482915\n\nOnly to listen: PIN 904733\nOne tap: +493012345679,,2,,3,,904733\n",
		"Family call\n**72\n",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %q\nwant %q", got, want)
	}
	// a number for some rooms, by their PINs: not a way to the others
	one := &File{Nodes: map[string]NodeFile{"a": {Accounts: []proto.Account{
		acc("+493012345678", "", `{"start":"r","blocks":{"r":{"type":"room","by_pin":true,"rooms":["family","club"]}}}`)}}}}
	if w := one.Ways("family"); len(w) != 1 || !w[0].PIN {
		t.Errorf("its room: %+v", w)
	}
	if w := one.Ways("other"); len(w) != 0 {
		t.Errorf("another room: %+v", w)
	}
	// the invitation is for everybody, the PIN of the host is not
	fam.HostPIN, fam.WaitForHost, fam.Record = "661177", true, true
	for _, w := range f.Ways("family") {
		if text := w.Text(fam); strings.Contains(text, "661177") || !strings.Contains(text, "music until the host") ||
			!strings.Contains(text, "recorded") {
			t.Errorf("with a host: %q", text)
		}
	}
	// behind a router: what people call, not what the account answers
	f.Nodes["b"].Accounts[1].PublicNumber = "030 12345680"
	if w := f.Ways("family"); len(w) != 3 || w[2].Number != "+493012345680" {
		t.Errorf("a public number: %+v", w)
	}
	if w := f.Ways("other"); len(w) != 2 {
		t.Errorf("another room: %+v", w)
	}
}
