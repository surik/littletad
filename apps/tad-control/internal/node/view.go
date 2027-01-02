// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

package node

import (
	"encoding/json"
	"sort"
	"strings"
	"time"

	"littletad/tad-control/internal/proto"
)

// AccountView is an account as the status page shows it: its registration
// and, below it, the numbers it answers.
type AccountView struct {
	ID        string
	Node      string
	Registrar string // the registrar's host; "" for a local account
	Local     bool   // no registrar: reached only from inside
	State     string // registered, failed, unregistered; "" before a report
	Code      int
	ExpiresS  int
	Since     time.Time
	Public    string // what people call, if that is not what it answers
	Lines     []LineView
}

// LineView is one line of an account: the numbers it answers and the
// scenario that answers them.
type LineView struct {
	Line     string
	Own      string // the account's own user, when it has no lines
	Numbers  []string
	Prefixes []string
	Any      bool
	Driver   string     // "node" or "control_plane"
	Scenario string     // the scenario's file name, "" for an inline one
	File     string     // the scenario file's path, for the editor
	Steps    []FlowStep // the start of the scenario, in words
	Calls    int        // live calls on this line
}

// FlowStep is one step of a scenario summary: a menu key and where it
// leads, or (Key "") a block on the way from the start.
type FlowStep struct {
	Key  string
	Name string
}

// Problem is something the page lists on top, while it lasts.
type Problem struct {
	Kind    string // registration, offline, draining, sounds
	Node    string
	Account string
	Code    int
	Since   time.Time
	Numbers []string
	Drained bool
	Idle    bool     // offline, and it has no accounts that could ring
	Files   []string // sounds the node could not load
	Why     string   // the first of them, in the node's words
}

func connected(nodes []Status, id string) bool {
	for _, n := range nodes {
		if n.ID == id {
			return true
		}
	}
	return false
}

// accountViews lists the configured accounts of a node with their
// registration (from reported) and the live calls on each line.
func accountViews(node string, configured []proto.Account, reported []AccountStatus, calls []CallStatus) []AccountView {
	var out []AccountView
	for _, a := range configured {
		v := AccountView{ID: a.Account, Node: node, Registrar: host(a.Registrar), Local: a.Registrar == "", Public: a.PublicNumber}
		for _, r := range reported {
			if r.ID == a.Account {
				v.State, v.Code, v.ExpiresS, v.Since = r.State, r.Code, r.ExpiresS, r.Since
			}
		}
		count := func(line string) int {
			n := 0
			for _, c := range calls {
				if c.Account == a.Account && (line == "" || c.Line == line) {
					n++
				}
			}
			return n
		}
		if len(a.Lines) == 0 {
			v.Lines = []LineView{{Own: a.User, Driver: driverOf(a.Driver, a.Scenario),
				Scenario: a.ScenarioName, File: a.ScenarioFile, Steps: Steps(a.Scenario), Calls: count("")}}
		}
		for _, l := range a.Lines {
			v.Lines = append(v.Lines, LineView{Line: l.Line, Numbers: l.Numbers,
				Prefixes: l.Prefixes, Any: l.Any, Driver: driverOf(l.Driver, l.Scenario),
				Scenario: l.ScenarioName, File: l.ScenarioFile, Steps: Steps(l.Scenario), Calls: count(l.Line)})
		}
		out = append(out, v)
	}
	return out
}

// sortAccounts puts accounts with a registrar first, failed ones on top,
// then by name; local accounts after them.
func sortAccounts(a []AccountView) {
	rank := func(v AccountView) int {
		switch {
		case v.Local:
			return 2
		case v.State == "failed":
			return 0
		}
		return 1
	}
	sort.SliceStable(a, func(i, j int) bool {
		if ri, rj := rank(a[i]), rank(a[j]); ri != rj {
			return ri < rj
		}
		if a[i].ID != a[j].ID {
			return a[i].ID < a[j].ID
		}
		return a[i].Node < a[j].Node
	})
}

// numbers are what an account answers, for a problem line.
func (v AccountView) numbers() []string {
	var out []string
	for _, l := range v.Lines {
		if l.Own != "" {
			out = append(out, l.Own)
		}
		out = append(out, l.Numbers...)
		for _, p := range l.Prefixes {
			out = append(out, p+"…")
		}
		if l.Any {
			out = append(out, "any other number")
		}
	}
	return out
}

// host is the host of a registrar URI: "sip:sip.example.com;transport=tcp"
// gives "sip.example.com".
func host(uri string) string {
	h := strings.TrimPrefix(strings.TrimPrefix(uri, "sips:"), "sip:")
	if i := strings.IndexAny(h, ";?>"); i >= 0 {
		h = h[:i]
	}
	if i := strings.LastIndex(h, "@"); i >= 0 {
		h = h[i+1:]
	}
	return h
}

func driverOf(driver string, scenario json.RawMessage) string {
	switch {
	case driver != "":
		return driver
	case len(scenario) > 0:
		return "node"
	}
	return "control_plane"
}

// maxSteps bounds a scenario summary.
const maxSteps = 6

// Steps summarizes the start of a scenario (docs/scenario.md): from the
// start block along "next" to the first menu, whose keys it lists with
// where they lead. Answer blocks are left out: every call is answered.
// Without a menu it lists the blocks on the way.
func Steps(raw json.RawMessage) []FlowStep {
	if len(raw) == 0 {
		return nil
	}
	type option struct {
		Keys string `json:"keys"`
		Next string `json:"next"`
	}
	type block struct {
		Type    string   `json:"type"`
		Name    string   `json:"name"`
		Next    string   `json:"next"`
		Options []option `json:"options"`
		Open    string   `json:"open"`
		Closed  string   `json:"closed"`
	}
	var sc struct {
		Start  string           `json:"start"`
		Blocks map[string]block `json:"blocks"`
	}
	if json.Unmarshal(raw, &sc) != nil {
		return nil
	}
	label := func(id string) string {
		if b, ok := sc.Blocks[id]; ok && b.Name != "" {
			return b.Name
		}
		return id
	}
	var out []FlowStep
	seen := map[string]bool{}
	for id := sc.Start; id != "" && !seen[id] && len(out) < maxSteps; {
		seen[id] = true
		b, ok := sc.Blocks[id]
		if !ok {
			break
		}
		if b.Type == "menu" {
			out = append(out, FlowStep{Name: label(id)})
			for _, o := range b.Options {
				if len(out) > maxSteps {
					break
				}
				out = append(out, FlowStep{Key: o.Keys, Name: label(o.Next)})
			}
			break
		}
		if b.Type == "hours" {
			out = append(out, FlowStep{Name: label(id)}, FlowStep{Key: "open", Name: label(b.Open)}, FlowStep{Key: "closed", Name: label(b.Closed)})
			break
		}
		if b.Type != "answer" {
			out = append(out, FlowStep{Name: label(id)})
		}
		id = b.Next
	}
	return out
}
