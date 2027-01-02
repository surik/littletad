// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

package node

import (
	"log/slog"
	"path"
	"slices"
	"sort"
	"strings"
	"time"

	"littletad/tad-control/internal/proto"
)

// callState is what the status page shows about a call, kept up to date
// from its events and from the commands its scenario sent.
type callState struct {
	Answered    time.Time
	Room        string
	LastRoom    string // the last room the call was in, kept after it left
	Joined      time.Time
	Waiting     bool   // in a room: for the host
	Role        string // in a room: speaker, listener or host ("" if the node did not say)
	Muted       bool
	Playing     []string
	PlayTag     string
	PlayLoop    bool
	Tone        string
	Digits      string
	Dialed      string
	Bridged     bool
	Transferred string
	Block       string // node-driven calls: the scenario block, and its type
	BlockType   string
}

// maxDigits is how many of the last digits a call keeps for the page.
const maxDigits = 24

func (c *Call) update(f func(*callState)) {
	c.smu.Lock()
	f(&c.st)
	c.smu.Unlock()
}

func (c *Call) state() callState {
	c.smu.Lock()
	defer c.smu.Unlock()
	return c.st
}

// observe updates the call's state from one of its events.
func (c *Call) observe(name string, d *proto.CallEvent) {
	c.update(func(s *callState) {
		switch name {
		case "call.answered":
			s.Answered = time.Now()
		case "call.block":
			s.Block, s.BlockType = d.Block, d.Type
		case "call.dtmf":
			s.Digits += d.Digit
			if len(s.Digits) > maxDigits {
				s.Digits = s.Digits[len(s.Digits)-maxDigits:]
			}
		case "call.play_done":
			if d.Leg != "b" && d.Tag == s.PlayTag {
				s.Playing = nil
			}
		case "call.joined":
			// joining stops the call's prompt and tone on the node
			if s.Room != d.Room {
				s.Joined = time.Now()
			}
			s.Room, s.LastRoom, s.Playing, s.Tone = d.Room, d.Room, nil, ""
			s.Role, s.Waiting = d.Role, d.Waiting
			if d.Muted != nil {
				s.Muted = *d.Muted
			}
		case "call.left":
			s.Room, s.Role, s.Muted, s.Waiting = "", "", false, false
		case "call.dial_answered":
			s.Bridged = true
		case "call.dial_ended":
			s.Dialed, s.Bridged = "", false
		}
	})
}

// Snapshot is the state of the control plane for the status page.
type Snapshot struct {
	Nodes    []Status // connected ones and the expected ones that are not
	Accounts []AccountView
	Problems []Problem
	Live     []CallStatus // the calls of all nodes, oldest first
	Rooms    []Room
	Recent   []EndedCall
	Calls    int
	// Registered and SIPAccounts: accounts with a registrar, and how many
	// of them are registered.
	Registered, SIPAccounts int
	Online                  int      // connected nodes
	Local                   []string // the local accounts' ids, each once
}

// Status of a node.
type Status struct {
	ID        string
	Version   string
	MaxCalls  int
	Connected time.Time
	Calls     []CallStatus
	Load      *proto.Heartbeat // last heartbeat; nil before the first
	Draining  bool             // node.drain sent, or reported by a heartbeat
	Drained   bool             // node.drained received
	Accounts  []AccountStatus  // configured ones first, then others reported
	Offline   bool             // expected (Config.Nodes) but not connected
}

// AccountStatus is an account and its registration, as the node reported
// it. State is "" until the node reports one (accounts without a
// registrar never do).
type AccountStatus struct {
	ID        string
	URI       string // sip:user@domain, for configured accounts
	Registrar string
	State     string
	Code      int
	ExpiresS  int
	Since     time.Time
}

// CallStatus describes one live call.
type CallStatus struct {
	ID       string
	Node     string
	Account  string
	Line     string
	Called   string // the normalized number
	From     string
	Remote   string
	Started  time.Time
	Answered time.Time
	State    string // calling (Outgoing), ringing, answered, in room, dialing, bridged, transferred
	Room     string
	Joined   time.Time
	Role     string // in a room: speaker, listener or host
	Waiting  bool   // in a room: for the host
	Muted    bool   // in a room
	Driver   string // "node" or "control_plane"
	Now      string // the scenario block, or what the caller hears
	Digits   string
	Peer     string // the B leg's URI, or where the call was transferred
	Outgoing bool   // the node called From, to put them into a room
}

// Room is a conference room and the calls in it, across nodes.
type Room struct {
	Name    string
	Node    string
	Members []CallStatus // by join time
	Calling []CallStatus // being called into the room, not there yet
	Through []string     // the node's accounts that can call somebody in
	Since   time.Time    // first member's join time
}

// EndedCall is a recently finished call.
type EndedCall struct {
	ID       string
	Node     string
	Account  string
	Line     string
	Called   string
	From     string
	Started  time.Time
	Ended    time.Time
	Talk     time.Duration // since answer; 0 if never answered
	Reason   string
	Code     int
	LastRoom string
	Outgoing bool // as for CallStatus

	NoMessage string // recorded, but nothing kept: silence, short
}

// Waiting is whether they hear music and not each other: no host is there yet.
func (r Room) Waiting() bool {
	return slices.ContainsFunc(r.Members, func(c CallStatus) bool { return c.Waiting })
}

const recentMax = 20

func (c *Call) status(node string) CallStatus {
	st := c.state()
	cs := CallStatus{
		ID: c.ID, Node: node, Account: c.Incoming.Account, From: c.Incoming.From,
		Line: c.Incoming.Line, Called: c.Incoming.Called,
		Remote: c.Incoming.Remote, Started: c.Started, Answered: st.Answered,
		Room: st.Room, Joined: st.Joined, Role: st.Role, Muted: st.Muted, Waiting: st.Waiting,
		Digits: st.Digits, Driver: c.Incoming.Driver,
	}
	if c.Invited != nil {
		cs.From, cs.Outgoing = peerOf(c.Invited.URI), true
	}
	switch {
	case st.Transferred != "":
		cs.State, cs.Peer = "transferred", st.Transferred
	case st.Room != "":
		cs.State = "in room"
	case st.Bridged:
		cs.State, cs.Peer = "bridged", st.Dialed
	case st.Dialed != "":
		cs.State, cs.Peer = "dialing", st.Dialed
	case !st.Answered.IsZero():
		cs.State = "answered"
	case c.Invited != nil:
		cs.State, cs.Peer = "calling", "for "+c.Invited.Room
	default:
		cs.State = "ringing"
	}
	switch {
	case st.Block != "":
		cs.Now = st.Block + " (" + st.BlockType + ")"
	case st.Tone != "":
		cs.Now = "tone " + st.Tone
	case len(st.Playing) > 0:
		names := make([]string, len(st.Playing))
		for i, f := range st.Playing {
			names[i] = path.Base(f)
		}
		cs.Now = strings.Join(names, ", ")
		if st.PlayLoop {
			cs.Now += " (loop)"
		}
	}
	return cs
}

// ended records a finished call for the page.
func (r *Registry) ended(node string, c *Call, d *proto.CallEvent) {
	st := c.state()
	e := EndedCall{
		ID: c.ID, Node: node, Account: c.Incoming.Account, From: c.Incoming.From,
		Line: c.Incoming.Line, Called: c.Incoming.Called,
		Started: c.Started, Ended: time.Now(), Reason: d.Reason, Code: d.Code,
		LastRoom: st.LastRoom,
	}
	if c.Invited != nil {
		e.From, e.Outgoing, e.LastRoom = peerOf(c.Invited.URI), true, c.Invited.Room
	}
	if !st.Answered.IsZero() {
		e.Talk = e.Ended.Sub(st.Answered)
	}
	// the node's times are the right ones: the event may come much later
	if r := d.CDR; r != nil {
		if r.A.EndedAt > 0 {
			e.Ended = msTime(r.A.EndedAt)
		}
		if r.A.AnsweredAt > 0 && r.A.EndedAt > 0 {
			e.Talk = time.Duration(r.A.EndedAt-r.A.AnsweredAt) * time.Millisecond
		}
		if r.Room != "" {
			e.LastRoom = r.Room
		}
		e.NoMessage = r.NoMessage
	}
	slog.Info("call ended", "node", node, "call", c.ID, "account", e.Account,
		"reason", e.Reason, "code", e.Code, "driver", c.Incoming.Driver)
	// the file first: what the page shows is there after a restart
	if r.cfg.Calls != nil {
		if err := r.cfg.Calls.add(e); err != nil {
			slog.Error("call log: call not written", "call", c.ID, "err", err)
		}
	}
	r.hmu.Lock()
	r.recent = append([]EndedCall{e}, r.recent...)
	if len(r.recent) > recentMax {
		r.recent = r.recent[:recentMax]
	}
	r.hmu.Unlock()
}

// Snapshot returns the state of all nodes (sorted by id), the conference
// rooms with their members, and the recently ended calls.
func (r *Registry) Snapshot() Snapshot {
	r.mu.Lock()
	nodes := make([]*Node, 0, len(r.nodes))
	for _, n := range r.nodes {
		nodes = append(nodes, n)
	}
	r.mu.Unlock()

	var snap Snapshot
	rooms := map[string]*Room{}
	for _, n := range nodes {
		s := Status{ID: n.ID, Version: n.Version, MaxCalls: n.MaxCalls,
			Connected: n.Connected, Load: n.load.Load(), Drained: n.drained.Load()}
		s.Draining = s.Drained || (s.Load != nil && s.Load.Draining)
		cfg := r.configFor(n.ID).Accounts
		s.Accounts = n.accountStatus(cfg)
		n.cmu.Lock()
		calls := make([]*Call, 0, len(n.calls))
		for _, c := range n.calls {
			calls = append(calls, c)
		}
		n.cmu.Unlock()
		calling := map[string][]CallStatus{} // by room
		for _, c := range calls {
			cs := c.status(n.ID)
			s.Calls = append(s.Calls, cs)
			if cs.State == "calling" {
				calling[c.Invited.Room] = append(calling[c.Invited.Room], cs)
			}
			if cs.Room == "" {
				continue
			}
			key := n.ID + "\x00" + cs.Room // rooms are per node
			rm := rooms[key]
			if rm == nil {
				rm = &Room{Name: cs.Room, Node: n.ID}
				rooms[key] = rm
			}
			rm.Members = append(rm.Members, cs)
		}
		through := dialAccounts(s.Accounts)
		for _, rm := range rooms {
			if rm.Node == n.ID {
				rm.Calling, rm.Through = calling[rm.Name], through
				sort.Slice(rm.Calling, func(i, j int) bool { return rm.Calling[i].Started.Before(rm.Calling[j].Started) })
			}
		}
		sort.Slice(s.Calls, func(i, j int) bool { return s.Calls[i].Started.Before(s.Calls[j].Started) })
		snap.Calls += len(s.Calls)
		snap.Live = append(snap.Live, s.Calls...)
		snap.Accounts = append(snap.Accounts, accountViews(n.ID, cfg, s.Accounts, s.Calls)...)
		if s.Draining {
			snap.Problems = append(snap.Problems, Problem{Kind: "draining", Node: n.ID, Drained: s.Drained})
		}
		if m := n.missing.Load(); m != nil && len(m.Missing) > 0 {
			p := Problem{Kind: "sounds", Node: n.ID, Why: m.Missing[0].Error}
			for _, f := range m.Missing {
				p.Files = append(p.Files, f.File)
			}
			snap.Problems = append(snap.Problems, p)
		}
		snap.Nodes = append(snap.Nodes, s)
	}
	snap.Online = len(snap.Nodes)
	var expected []string
	if r.cfg.Nodes != nil {
		expected = r.cfg.Nodes()
	}
	for _, id := range expected {
		if !connected(snap.Nodes, id) {
			accounts := r.configFor(id).Accounts
			snap.Nodes = append(snap.Nodes, Status{ID: id, Offline: true})
			snap.Problems = append(snap.Problems, Problem{Kind: "offline", Node: id, Idle: len(accounts) == 0})
			snap.Accounts = append(snap.Accounts, accountViews(id, accounts, nil, nil)...)
		}
	}
	sort.Slice(snap.Nodes, func(i, j int) bool { return snap.Nodes[i].ID < snap.Nodes[j].ID })
	sort.Slice(snap.Live, func(i, j int) bool { return snap.Live[i].Started.Before(snap.Live[j].Started) })
	sortAccounts(snap.Accounts)
	seenLocal := map[string]bool{}
	for _, a := range snap.Accounts {
		if a.Local {
			if !seenLocal[a.ID] {
				seenLocal[a.ID] = true
				snap.Local = append(snap.Local, a.ID)
			}
			continue
		}
		snap.SIPAccounts++
		if a.State == "registered" {
			snap.Registered++
		} else if a.State == "failed" {
			snap.Problems = append(snap.Problems, Problem{Kind: "registration", Node: a.Node,
				Account: a.ID, Code: a.Code, Since: a.Since, Numbers: a.numbers()})
		}
	}

	for _, rm := range rooms {
		sort.Slice(rm.Members, func(i, j int) bool { return rm.Members[i].Joined.Before(rm.Members[j].Joined) })
		rm.Since = rm.Members[0].Joined
		snap.Rooms = append(snap.Rooms, *rm)
	}
	sort.Slice(snap.Rooms, func(i, j int) bool {
		a, b := snap.Rooms[i], snap.Rooms[j]
		if len(a.Members) != len(b.Members) {
			return len(a.Members) > len(b.Members)
		}
		return a.Name < b.Name
	})

	r.hmu.Lock()
	for _, e := range r.recent {
		if !r.cfg.Calls.old(e.Ended) {
			snap.Recent = append(snap.Recent, e)
		}
	}
	r.hmu.Unlock()
	return snap
}

// accountStatus lists the configured accounts with their last report, then
// accounts the node reported that are not configured here (from its file).
func (n *Node) accountStatus(configured []proto.Account) []AccountStatus {
	n.amu.Lock()
	defer n.amu.Unlock()
	var out []AccountStatus
	seen := map[string]bool{}
	for _, a := range configured {
		st := AccountStatus{ID: a.Account, URI: "sip:" + a.User + "@" + a.Domain,
			Registrar: a.Registrar}
		if r, ok := n.accounts[a.Account]; ok {
			st.State, st.Code, st.ExpiresS, st.Since = r.State, r.Code, r.ExpiresS, r.Since
		}
		out = append(out, st)
		seen[a.Account] = true
	}
	var rest []AccountStatus
	for id, r := range n.accounts {
		if !seen[id] {
			rest = append(rest, AccountStatus{ID: id, State: r.State, Code: r.Code,
				ExpiresS: r.ExpiresS, Since: r.Since})
		}
	}
	sort.Slice(rest, func(i, j int) bool { return rest[i].ID < rest[j].ID })
	return append(out, rest...)
}
