// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

package node

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"littletad/tad-control/internal/proto"
)

// fakeNode is the node side of the protocol, driven by the test.
type fakeNode struct {
	t    *testing.T
	conn *websocket.Conn
}

func dial(t *testing.T, srv *httptest.Server, subprotocol string) (*websocket.Conn, error) {
	d := websocket.Dialer{Subprotocols: []string{subprotocol}}
	url := "ws" + strings.TrimPrefix(srv.URL, "http") + "/v1/node"
	conn, _, err := d.Dial(url, nil)
	return conn, err
}

func (f *fakeNode) send(env proto.Envelope) {
	f.t.Helper()
	if err := f.conn.WriteJSON(env); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fakeNode) recv() proto.Envelope {
	f.t.Helper()
	f.conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	var env proto.Envelope
	if err := f.conn.ReadJSON(&env); err != nil {
		f.t.Fatal(err)
	}
	return env
}

func raw(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

func hello(id, token string) proto.Envelope {
	return proto.Envelope{Kind: proto.KindHello, Data: raw(map[string]any{
		"proto": proto.Version, "node_id": id, "token": token, "version": "test",
		"capacity": map[string]int{"max_calls": 4}, "calls": []any{},
	})}
}

func connect(t *testing.T, srv *httptest.Server) *fakeNode {
	conn, err := dial(t, srv, proto.Subprotocol)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	f := &fakeNode{t, conn}
	f.send(hello("n1", "secret"))
	if w := f.recv(); w.Kind != proto.KindWelcome {
		t.Fatalf("want welcome, got %+v", w)
	}
	cfg := f.recv()
	if cfg.Kind != proto.KindCmd || cfg.Op != "node.configure" {
		t.Fatalf("want node.configure, got %+v", cfg)
	}
	var c proto.Configure
	json.Unmarshal(cfg.Data, &c)
	if len(c.DialAllow) != 1 || c.DialAllow[0] != "^sip:" {
		t.Fatalf("configure data: %s", cfg.Data)
	}
	f.send(proto.Envelope{Kind: proto.KindAck, ID: cfg.ID})
	return f
}

func TestCallFlow(t *testing.T) {
	answered := make(chan string, 1)
	reg := NewRegistry(Config{
		Tokens:    map[string]string{"n1": "secret"},
		Configure: proto.Configure{DialAllow: []string{"^sip:"}},
		Handler: func(ctx context.Context, c *Call) {
			if err := c.Answer(); err != nil {
				answered <- "answer: " + err.Error()
				return
			}
			for ev := range c.Events {
				if ev.Name == "call.dtmf" {
					err := c.Play([]string{"x.wav"}, PlayOpts{Tag: ev.Digit})
					if err != nil {
						answered <- "play: " + err.Error()
					} else {
						answered <- "ok " + c.Incoming.Header("x-room")
					}
				}
			}
		},
	})
	srv := httptest.NewServer(reg)
	defer srv.Close()
	f := connect(t, srv)

	f.send(proto.Envelope{Kind: proto.KindEvent, Event: "call.incoming", Seq: 1, Call: "C1",
		Data: raw(proto.Incoming{Account: "menu",
			Headers: map[string][]string{"X-Room": {"room-7"}}})})

	cmd := f.recv()
	if cmd.Op != "call.answer" || cmd.Call != "C1" {
		t.Fatalf("want call.answer for C1, got %+v", cmd)
	}
	f.send(proto.Envelope{Kind: proto.KindAck, ID: cmd.ID})

	f.send(proto.Envelope{Kind: proto.KindEvent, Event: "call.dtmf", Seq: 2, Call: "C1",
		Data: raw(proto.CallEvent{Digit: "5"})})
	cmd = f.recv()
	var play struct {
		Files []string `json:"files"`
		Tag   string   `json:"tag"`
	}
	json.Unmarshal(cmd.Data, &play)
	if cmd.Op != "call.play" || play.Tag != "5" || len(play.Files) != 1 {
		t.Fatalf("want call.play with tag 5, got %+v %s", cmd, cmd.Data)
	}
	f.send(proto.Envelope{Kind: proto.KindError, ID: cmd.ID,
		Data: raw(proto.Error{Code: "not_found", Message: "x.wav"})})
	if got := <-answered; got != "play: not_found: x.wav" {
		t.Fatalf("scenario saw %q", got)
	}

	// call.ended closes the event channel: the scenario returns
	f.send(proto.Envelope{Kind: proto.KindEvent, Event: "call.ended", Seq: 3, Call: "C1",
		Data: raw(proto.CallEvent{Reason: "remote_hangup", Code: 200})})
	deadline := time.Now().Add(2 * time.Second)
	for {
		s := reg.Snapshot()
		if len(s.Nodes) == 1 && len(s.Nodes[0].Calls) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("call not removed: %+v", s)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestBadToken(t *testing.T) {
	reg := NewRegistry(Config{Tokens: map[string]string{"n1": "secret"},
		Handler: func(context.Context, *Call) {}})
	srv := httptest.NewServer(reg)
	defer srv.Close()

	conn, err := dial(t, srv, proto.Subprotocol)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.WriteJSON(hello("n1", "wrong"))
	conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	_, _, err = conn.ReadMessage()
	if !websocket.IsCloseError(err, proto.CloseBadAuth) {
		t.Fatalf("want close %d, got %v", proto.CloseBadAuth, err)
	}
}

// The id is not listed, so its token in the list reads as "": so must not
// an empty one of the node.
func TestUnknownNodeWithoutToken(t *testing.T) {
	srv := httptest.NewServer(NewRegistry(Config{Tokens: map[string]string{"n1": "secret", "n2": ""}}))
	defer srv.Close()
	for _, id := range []string{"n2", "n3"} {
		conn, err := dial(t, srv, proto.Subprotocol)
		if err != nil {
			t.Fatal(err)
		}
		conn.WriteJSON(hello(id, ""))
		conn.SetReadDeadline(time.Now().Add(3 * time.Second))
		if _, _, err = conn.ReadMessage(); !websocket.IsCloseError(err, proto.CloseBadAuth) {
			t.Errorf("%s: want close %d, got %v", id, proto.CloseBadAuth, err)
		}
		conn.Close()
	}
}

// Who may connect at all, before the hello.
func TestAdmit(t *testing.T) {
	tokens := map[string]string{"n1": "secret", "n2": "other", "n3": ""}
	for _, c := range []struct {
		name    string
		tokens  map[string]string
		proxied bool
		auth    string
		want    int
	}{
		{"same network, no tokens set", nil, false, "", 101},
		{"same network, token only in hello", tokens, false, "", 101},
		{"same network, token", tokens, false, "Bearer secret", 101},
		{"same network, wrong token", tokens, false, "Bearer nope", 401},
		{"proxy, no tokens set", nil, true, "Bearer secret", 403},
		{"proxy, token", tokens, true, "Bearer other", 101},
		{"proxy, wrong token", tokens, true, "Bearer nope", 401},
		{"proxy, no token", tokens, true, "", 401},
		{"proxy, empty token", tokens, true, "Bearer ", 401},
		{"proxy, the page's password", tokens, true, "Basic c2VjcmV0", 401},
	} {
		srv := httptest.NewServer(NewRegistry(Config{Tokens: c.tokens}))
		h := http.Header{}
		if c.auth != "" {
			h.Set("Authorization", c.auth)
		}
		if c.proxied {
			h.Set("X-Forwarded-For", "192.0.2.7")
		}
		d := websocket.Dialer{Subprotocols: []string{proto.Subprotocol}}
		conn, resp, err := d.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), h)
		if resp == nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if resp.StatusCode != c.want {
			t.Errorf("%s: %d, want %d", c.name, resp.StatusCode, c.want)
		}
		if conn != nil {
			conn.Close()
		}
		srv.Close()
	}
}

func TestWrongSubprotocol(t *testing.T) {
	reg := NewRegistry(Config{Handler: func(context.Context, *Call) {}})
	srv := httptest.NewServer(reg)
	defer srv.Close()

	conn, err := dial(t, srv, "something-else")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	_, _, err = conn.ReadMessage()
	if !websocket.IsCloseError(err, proto.CloseBadProto) {
		t.Fatalf("want close %d, got %v", proto.CloseBadProto, err)
	}
}

func TestReplacedConnection(t *testing.T) {
	reg := NewRegistry(Config{Configure: proto.Configure{DialAllow: []string{"^sip:"}},
		Handler: func(context.Context, *Call) {}})
	srv := httptest.NewServer(reg)
	defer srv.Close()

	first := connect(t, srv)
	connect(t, srv)
	first.conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	_, _, err := first.conn.ReadMessage()
	if !websocket.IsCloseError(err, proto.CloseReplaced) {
		t.Fatalf("want close %d, got %v", proto.CloseReplaced, err)
	}
}

func TestAccountsRegistrationLoadAndDrain(t *testing.T) {
	cpu := 0.25
	reg := NewRegistry(Config{
		Configure: proto.Configure{
			DialAllow: []string{"^sip:"},
			Accounts: []proto.Account{
				{Account: "acc-1", User: "1001", Domain: "example.com", Registrar: "sip:example.com"},
				{Account: "acc-2", User: "1002", Domain: "example.com"},
			},
		},
		Handler: func(context.Context, *Call) {},
	})
	srv := httptest.NewServer(reg)
	defer srv.Close()

	conn, err := dial(t, srv, proto.Subprotocol)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	f := &fakeNode{t, conn}
	f.send(hello("n1", ""))
	f.recv() // welcome
	cfg := f.recv()
	var c proto.Configure
	json.Unmarshal(cfg.Data, &c)
	if cfg.Op != "node.configure" || len(c.Accounts) != 2 || c.Accounts[0].Registrar != "sip:example.com" {
		t.Fatalf("configure without the accounts: %s", cfg.Data)
	}
	f.send(proto.Envelope{Kind: proto.KindAck, ID: cfg.ID})

	f.send(proto.Envelope{Kind: proto.KindEvent, Event: "account.registration", Seq: 1,
		Acct: "acc-1", Data: raw(proto.Registration{State: "registered", Code: 200, ExpiresS: 600})})
	f.send(proto.Envelope{Kind: proto.KindEvent, Event: "account.registration", Seq: 2,
		Acct: "file-acc", Data: raw(proto.Registration{State: "failed", Code: 403})})
	f.send(proto.Envelope{Kind: proto.KindHeartbeat,
		Data: raw(proto.Heartbeat{Calls: 3, Rooms: 1, CPU: &cpu})})

	var s Status
	waitFor(t, func() bool {
		snap := reg.Snapshot()
		if len(snap.Nodes) != 1 {
			return false
		}
		s = snap.Nodes[0]
		return s.Load != nil && len(s.Accounts) == 3 && s.Accounts[2].State != ""
	})
	if s.Load.Calls != 3 || *s.Load.CPU != 0.25 || s.Draining {
		t.Fatalf("load: %+v", s)
	}
	a := s.Accounts
	if a[0].ID != "acc-1" || a[0].State != "registered" || a[0].ExpiresS != 600 ||
		a[0].URI != "sip:1001@example.com" {
		t.Fatalf("acc-1: %+v", a[0])
	}
	if a[1].ID != "acc-2" || a[1].State != "" {
		t.Fatalf("acc-2 (no registrar, no report): %+v", a[1])
	}
	if a[2].ID != "file-acc" || a[2].State != "failed" || a[2].Code != 403 {
		t.Fatalf("reported account not configured here: %+v", a[2])
	}

	// drain: command, ack, then node.drained
	done := make(chan error, 1)
	go func() { done <- reg.Node("n1").Drain(context.Background()) }()
	cmd := f.recv()
	if cmd.Op != "node.drain" {
		t.Fatalf("want node.drain, got %+v", cmd)
	}
	f.send(proto.Envelope{Kind: proto.KindAck, ID: cmd.ID})
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	f.send(proto.Envelope{Kind: proto.KindEvent, Event: "node.drained", Seq: 3})
	waitFor(t, func() bool {
		n := reg.Snapshot().Nodes
		return len(n) == 1 && n[0].Drained && n[0].Draining
	})
	if reg.Node("nope") != nil {
		t.Fatal("unknown node found")
	}
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A call the node drives is only followed: no handler runs, the status
// shows the scenario block it is in.
func TestNodeDrivenCall(t *testing.T) {
	ran := make(chan bool, 1)
	reg := NewRegistry(Config{
		Tokens:    map[string]string{"n1": "secret"},
		Configure: proto.Configure{DialAllow: []string{"^sip:"}},
		Handler:   func(ctx context.Context, c *Call) { ran <- true },
	})
	srv := httptest.NewServer(reg)
	defer srv.Close()
	f := connect(t, srv)

	f.send(proto.Envelope{Kind: proto.KindEvent, Event: "call.incoming", Seq: 1, Call: "C2",
		Data: raw(proto.Incoming{Account: "menu", Driver: "node"})})
	f.send(proto.Envelope{Kind: proto.KindEvent, Event: "call.block", Seq: 2, Call: "C2",
		Data: raw(proto.CallEvent{Block: "main", Type: "menu"})})
	deadline := time.Now().Add(2 * time.Second)
	for {
		s := reg.Snapshot()
		if len(s.Nodes) == 1 && len(s.Nodes[0].Calls) == 1 &&
			s.Nodes[0].Calls[0].Now == "main (menu)" {
			if d := s.Nodes[0].Calls[0].Driver; d != "node" {
				t.Fatalf("driver %q", d)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("block not shown: %+v", s)
		}
		time.Sleep(10 * time.Millisecond)
	}
	select {
	case <-ran:
		t.Fatal("handler ran for a node-driven call")
	case <-time.After(100 * time.Millisecond):
	}
}

// A finished call keeps the room it was last in, and its node and line.
func TestEndedCallKeepsRoom(t *testing.T) {
	reg := NewRegistry(Config{
		Tokens:    map[string]string{"n1": "secret"},
		Configure: proto.Configure{DialAllow: []string{"^sip:"}},
	})
	srv := httptest.NewServer(reg)
	defer srv.Close()
	f := connect(t, srv)
	f.send(proto.Envelope{Kind: proto.KindEvent, Event: "call.incoming", Seq: 1, Call: "C3",
		Data: raw(proto.Incoming{Account: "easybell", Line: "main", Called: "+4930", Driver: "node"})})
	f.send(proto.Envelope{Kind: proto.KindEvent, Event: "call.joined", Seq: 2, Call: "C3",
		Data: raw(proto.CallEvent{Room: "room-1234"})})
	f.send(proto.Envelope{Kind: proto.KindEvent, Event: "call.left", Seq: 3, Call: "C3",
		Data: raw(proto.CallEvent{Room: "room-1234"})})
	f.send(proto.Envelope{Kind: proto.KindEvent, Event: "call.ended", Seq: 4, Call: "C3",
		Data: raw(proto.CallEvent{Reason: "remote_hangup", Code: 200})})
	s := waitSnap(t, reg, "call ended", func(s Snapshot) bool { return len(s.Recent) == 1 })
	e := s.Recent[0]
	if e.LastRoom != "room-1234" || e.Node != "n1" || e.Line != "main" || e.Called != "+4930" {
		t.Fatalf("ended call: %+v", e)
	}
}

// waitSnap polls the snapshot until ok, or fails after two seconds.
func waitSnap(t *testing.T, reg *Registry, what string, ok func(Snapshot) bool) Snapshot {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		s := reg.Snapshot()
		if ok(s) {
			return s
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: %+v", what, s)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Conference controls on node-driven calls: the room shows role and mute
// from call.joined, Mute sends call.mute, EndRoom hangs up every member.
func TestRoomControls(t *testing.T) {
	reg := NewRegistry(Config{
		Tokens:    map[string]string{"n1": "secret"},
		Configure: proto.Configure{DialAllow: []string{"^sip:"}},
	})
	srv := httptest.NewServer(reg)
	defer srv.Close()
	f := connect(t, srv)

	yes := true
	for i, id := range []string{"A", "B", "C"} {
		f.send(proto.Envelope{Kind: proto.KindEvent, Event: "call.incoming", Seq: uint64(10*i + 1), Call: id,
			Data: raw(proto.Incoming{Account: "conf", Driver: "node", From: "sip:" + id + "@x"})})
	}
	f.send(proto.Envelope{Kind: proto.KindEvent, Event: "call.joined", Seq: 2, Call: "A",
		Data: raw(proto.CallEvent{Room: "r1", Participants: 1, Role: "speaker"})})
	f.send(proto.Envelope{Kind: proto.KindEvent, Event: "call.joined", Seq: 12, Call: "B",
		Data: raw(proto.CallEvent{Room: "r1", Participants: 2, Role: "listener", Muted: &yes})})

	s := waitSnap(t, reg, "two in r1", func(s Snapshot) bool {
		return len(s.Rooms) == 1 && len(s.Rooms[0].Members) == 2
	})
	m := s.Rooms[0].Members
	if m[0].ID != "A" || m[0].Muted || m[1].ID != "B" || !m[1].Muted || m[1].Role != "listener" {
		t.Fatalf("members: %+v", m)
	}

	n := reg.Node("n1")
	a := n.Call("A")
	if a == nil || n.Call("nope") != nil {
		t.Fatal("Call lookup")
	}
	done := make(chan error, 1)
	go func() { done <- a.Mute(true) }()
	cmd := f.recv()
	if cmd.Op != "call.mute" || cmd.Call != "A" || string(cmd.Data) != `{"muted":true}` {
		t.Fatalf("mute cmd: %+v %s", cmd, cmd.Data)
	}
	f.send(proto.Envelope{Kind: proto.KindAck, ID: cmd.ID})
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !reg.Snapshot().Rooms[0].Members[0].Muted {
		t.Fatal("A not shown muted")
	}

	// a refused command: the state stays
	go func() { done <- a.Mute(false) }()
	cmd = f.recv()
	f.send(proto.Envelope{Kind: proto.KindError, ID: cmd.ID,
		Data: raw(map[string]string{"code": "bad_state", "message": "not in a room"})})
	if err := <-done; err == nil {
		t.Fatal("refusal not returned")
	}
	if !reg.Snapshot().Rooms[0].Members[0].Muted {
		t.Fatal("refused unmute changed the state")
	}

	type result struct {
		n   int
		err error
	}
	ended := make(chan result, 1)
	go func() { k, err := n.EndRoom("r1"); ended <- result{k, err} }()
	hung := map[string]bool{}
	for i := 0; i < 2; i++ {
		cmd := f.recv()
		if cmd.Op != "call.hangup" {
			t.Fatalf("want call.hangup, got %+v", cmd)
		}
		hung[cmd.Call] = true
		f.send(proto.Envelope{Kind: proto.KindAck, ID: cmd.ID})
	}
	if r := <-ended; r.err != nil || r.n != 2 {
		t.Fatalf("EndRoom: %d, %v", r.n, r.err)
	}
	if !hung["A"] || !hung["B"] || hung["C"] {
		t.Fatalf("hung up %v; C is not in the room", hung)
	}

	// call.left clears the room, role and mute
	f.send(proto.Envelope{Kind: proto.KindEvent, Event: "call.left", Seq: 3, Call: "A",
		Data: raw(proto.CallEvent{Room: "r1", Reason: "hangup"})})
	waitSnap(t, reg, "A out of the room", func(s Snapshot) bool {
		for _, c := range s.Nodes[0].Calls {
			if c.ID == "A" {
				return c.Room == "" && !c.Muted && c.Role == ""
			}
		}
		return false
	})
}

// A node that reconnects brings its calls along, and what ended meanwhile.
func TestCallsSurviveAReconnect(t *testing.T) {
	reg := NewRegistry(Config{Configure: proto.Configure{DialAllow: []string{"^sip:"}}})
	srv := httptest.NewServer(reg)
	defer srv.Close()
	conn, err := dial(t, srv, proto.Subprotocol)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	f := &fakeNode{t, conn}
	f.send(proto.Envelope{Kind: proto.KindHello, Data: raw(map[string]any{
		"proto": proto.Version, "node_id": "n1", "version": "test",
		"calls": []proto.LiveCall{
			{Call: "C1", Account: "meeting", Driver: "node", State: "active", Line: "main",
				From: "<sip:anna@example.com>", CreatedAt: 1_000_000, AnsweredAt: 1_002_000,
				Room: "talk", Role: "speaker", Muted: true, Block: "room", BlockType: "room"},
			{Call: "C2", Account: "meeting", Driver: "node", State: "early",
				URI: "sip:bob@example.com", InvitedTo: "talk", CreatedAt: 1_000_000},
		}})})
	f.recv() // welcome
	f.recv() // node.configure

	snap := reg.Snapshot()
	if len(snap.Rooms) != 1 || snap.Rooms[0].Name != "talk" ||
		len(snap.Rooms[0].Members) != 1 || len(snap.Rooms[0].Calling) != 1 {
		t.Fatalf("rooms: %+v", snap.Rooms)
	}
	m := snap.Rooms[0].Members[0]
	if m.ID != "C1" || m.Started.UnixMilli() != 1_000_000 || m.Answered.UnixMilli() != 1_002_000 ||
		!m.Muted || m.Line != "main" {
		t.Fatalf("member: %+v", m)
	}
	if reg.Node("n1").Call("C1") == nil {
		t.Fatal("C1 cannot be hung up")
	}

	end := func(call string, cdr *proto.CDR) {
		f.send(proto.Envelope{Kind: proto.KindEvent, Event: "call.ended", Call: call,
			Data: raw(proto.CallEvent{Reason: "remote_hangup", Code: 200, CDR: cdr})})
	}
	end("C0", &proto.CDR{Account: "office", Line: "l1", From: "<sip:eve@example.com>", Room: "old",
		CreatedAt: 500_000, A: proto.Leg{AnsweredAt: 501_000, EndedAt: 561_000}})
	end("C1", &proto.CDR{Account: "meeting", CreatedAt: 1_000_000,
		A: proto.Leg{AnsweredAt: 1_002_000, EndedAt: 1_012_000}})
	end("C9", nil) // nothing known of it at all: not a call to show
	deadline := time.Now().Add(3 * time.Second)
	for len(reg.Snapshot().Recent) < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	got := reg.Snapshot().Recent
	if len(got) != 2 {
		t.Fatalf("recent: %+v", got)
	}
	if e := got[1]; e.ID != "C0" || e.Account != "office" || e.From == "" || e.LastRoom != "old" ||
		e.Talk != time.Minute || e.Ended.UnixMilli() != 561_000 || e.Started.UnixMilli() != 500_000 {
		t.Fatalf("C0: %+v", e)
	}
	if e := got[0]; e.ID != "C1" || e.Talk != 10*time.Second || e.LastRoom != "talk" {
		t.Fatalf("C1: %+v", e)
	}
}

// Tokens made on the page, next to those of the environment or without.
func TestTokenSums(t *testing.T) {
	env := map[string]string{"n1": "secret"}
	sums := map[string]string{"n2": TokenSum("made")}
	for _, c := range []struct {
		name      string
		env       map[string]string
		id, token string
		proxied   bool
		want      bool
	}{
		{"its own", nil, "n2", "made", true, true},
		{"its own, same network", nil, "n2", "made", false, true},
		{"none, same network", nil, "n2", "", false, false},
		{"the sum is no token", nil, "n2", sums["n2"], true, false},
		{"another node, same network", nil, "n1", "", false, true},
		{"another node, proxy, none", nil, "n1", "", true, false},
		{"another node, proxy, the token of n2", nil, "n1", "made", true, false},
		{"both, of the environment", env, "n1", "secret", true, true},
		{"both, of the page", env, "n2", "made", true, true},
		{"both, crossed", env, "n2", "secret", true, false},
		{"both, unknown node", env, "n3", "", false, false},
	} {
		r := NewRegistry(Config{Tokens: c.env, TokenSums: func() map[string]string { return sums }})
		if got := r.mayBe(c.id, c.token, c.proxied); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}
