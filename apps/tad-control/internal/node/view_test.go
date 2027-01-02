// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

package node

import (
	"encoding/json"
	"reflect"
	"testing"

	"littletad/tad-control/internal/proto"
)

// A scenario is summarized by its first menu and where the keys lead;
// without a menu, by the blocks from the start. Answer blocks are left out.
func TestSteps(t *testing.T) {
	// the shape of demo/menu.json and demo/conf.json
	menu := json.RawMessage(`{"start":"answer","blocks":{
		"answer":{"type":"answer","next":"main"},
		"main":{"type":"menu","name":"Main menu","options":[{"keys":"1","next":"info"},{"keys":"3","next":"pin"}]},
		"info":{"type":"message","name":"Information","next":"main"},
		"pin":{"type":"input","name":"PIN entry","next":"room"}}}`)
	want := []FlowStep{{Name: "Main menu"}, {Key: "1", Name: "Information"}, {Key: "3", Name: "PIN entry"}}
	if got := Steps(menu); !reflect.DeepEqual(got, want) {
		t.Errorf("menu: %+v", got)
	}
	conf := json.RawMessage(`{"start":"pin","blocks":{
		"pin":{"type":"input","name":"PIN entry","next":"room"},
		"room":{"type":"room","name":"Room"},"end":{"type":"hangup"}}}`)
	want = []FlowStep{{Name: "PIN entry"}, {Name: "Room"}}
	if got := Steps(conf); !reflect.DeepEqual(got, want) {
		t.Errorf("conf: %+v", got)
	}
	// a loop ends the summary; a block without a name is shown by its id
	loop := json.RawMessage(`{"start":"a","blocks":{"a":{"type":"message","next":"b"},"b":{"type":"tone","next":"a"}}}`)
	if got := Steps(loop); !reflect.DeepEqual(got, []FlowStep{{Name: "a"}, {Name: "b"}}) {
		t.Errorf("loop: %+v", got)
	}
	if Steps(nil) != nil || Steps(json.RawMessage(`"x"`)) != nil {
		t.Error("no scenario gives steps")
	}
}

func TestHost(t *testing.T) {
	for in, want := range map[string]string{
		"sip:sip.example.com":            "sip.example.com",
		"sip:192.168.1.1;transport=tcp":  "192.168.1.1",
		"sips:user@reg.example.com:5061": "reg.example.com:5061",
		"":                               "",
	} {
		if got := host(in); got != want {
			t.Errorf("host(%q) = %q, want %q", in, got, want)
		}
	}
}

// Calls are counted per line; an account without lines counts all of its
// calls. Registration comes from the node's report.
func TestAccountViews(t *testing.T) {
	cfg := []proto.Account{
		{Account: "trunk", User: "u", Registrar: "sip:reg.example.com", Lines: []proto.Line{
			{Line: "main", Numbers: []string{"+4930"}, Scenario: json.RawMessage(`{}`), ScenarioName: "menu"},
			{Line: "rest", Any: true},
		}},
		{Account: "conf", User: "conf", Scenario: json.RawMessage(`{}`), ScenarioName: "conf"},
	}
	reported := []AccountStatus{{ID: "trunk", State: "failed", Code: 403}}
	calls := []CallStatus{
		{Account: "trunk", Line: "main"}, {Account: "trunk", Line: "main"},
		{Account: "trunk", Line: "rest"}, {Account: "conf"},
	}
	v := accountViews("n1", cfg, reported, calls)
	if len(v) != 2 || v[0].State != "failed" || v[0].Code != 403 || v[0].Registrar != "reg.example.com" || v[0].Local {
		t.Fatalf("trunk: %+v", v)
	}
	l := v[0].Lines
	if l[0].Calls != 2 || l[0].Scenario != "menu" || l[0].Driver != "node" ||
		l[1].Calls != 1 || l[1].Driver != "control_plane" {
		t.Errorf("trunk lines: %+v", l)
	}
	if !v[1].Local || v[1].Lines[0].Own != "conf" || v[1].Lines[0].Calls != 1 {
		t.Errorf("conf: %+v", v[1])
	}
	if got := v[0].numbers(); !reflect.DeepEqual(got, []string{"+4930", "any other number"}) {
		t.Errorf("numbers: %v", got)
	}

	all := []AccountView{{ID: "local", Local: true}, {ID: "b", State: "registered"}, {ID: "a"}, {ID: "z", State: "failed"}}
	sortAccounts(all)
	var ids []string
	for _, a := range all {
		ids = append(ids, a.ID)
	}
	if !reflect.DeepEqual(ids, []string{"z", "a", "b", "local"}) {
		t.Errorf("order: %v", ids)
	}
}

// An expected node that is not connected is listed, with its accounts and
// a problem.
func TestSnapshotOffline(t *testing.T) {
	r := NewRegistry(Config{Nodes: func() []string { return []string{"home"} }, ConfigureFor: func(string) proto.Configure {
		return proto.Configure{Accounts: []proto.Account{{Account: "trunk", User: "u", Registrar: "sip:r"}}}
	}})
	s := r.Snapshot()
	if len(s.Nodes) != 1 || !s.Nodes[0].Offline || s.Online != 0 {
		t.Errorf("nodes: %+v", s.Nodes)
	}
	if len(s.Problems) != 1 || s.Problems[0].Kind != "offline" || s.Problems[0].Node != "home" {
		t.Errorf("problems: %+v", s.Problems)
	}
	if len(s.Accounts) != 1 || s.SIPAccounts != 1 || s.Registered != 0 {
		t.Errorf("accounts: %+v", s.Accounts)
	}
}
