// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

package node

import (
	"context"
	"errors"
	"net/http/httptest"
	"reflect"
	"testing"

	"littletad/tad-control/internal/proto"
)

func TestDialURI(t *testing.T) {
	trunk := &proto.Account{Domain: "example.com", Registrar: "sip:reg.example.com:5070"}
	proxied := &proto.Account{Domain: "example.com", Registrar: "sip:reg.example.com", OutboundProxy: "sip:p.example.com"}
	for _, tc := range []struct {
		acc      *proto.Account
		to, want string
	}{
		{trunk, " +49 30 / 123-45.67 ", "sip:+49301234567@reg.example.com:5070"},
		{trunk, "+49 (0)30 1234567", "sip:+49301234567@reg.example.com:5070"},
		{trunk, "(030) 1234567", "sip:0301234567@reg.example.com:5070"},
		{trunk, "(0)30 1234567", "sip:0301234567@reg.example.com:5070"},
		{trunk, "**9#", "sip:**9%23@reg.example.com:5070"},
		{proxied, "030 1234567", "sip:0301234567@example.com"},
		{trunk, "sip:bob@example.org", "sip:bob@example.org"},
		{trunk, "bob", ""},
		{trunk, "030@evil.example", ""},
		{trunk, "sip:bob@example.org>;x", ""},
		{trunk, "", ""},
	} {
		got, err := dialURI(tc.acc, tc.to)
		if got != tc.want || (err != nil) != (tc.want == "") || (err != nil && !errors.Is(err, ErrInvalid)) {
			t.Errorf("dialURI(%q) = %q, %v; want %q", tc.to, got, err, tc.want)
		}
	}
	for uri, want := range map[string]string{
		"sip:+4930@reg.example.com": "+4930", "sip:**9%23@x": "**9#", "sip:bob@x": "sip:bob@x",
	} {
		if got := peerOf(uri); got != want {
			t.Errorf("peerOf(%q) = %q, want %q", uri, got, want)
		}
	}
}

// Calling somebody into a room: the command, the call while it rings, as a
// member, and once it has ended.
func TestInvite(t *testing.T) {
	reg := NewRegistry(Config{
		Tokens: map[string]string{"n1": "secret"},
		Configure: proto.Configure{DialAllow: []string{"^sip:"}, Accounts: []proto.Account{
			{Account: "trunk", User: "u", Domain: "example.com", Registrar: "sip:reg.example.com"},
			{Account: "conf", User: "conf", Domain: "example.com"}}},
	})
	srv := httptest.NewServer(reg)
	defer srv.Close()
	f := connect(t, srv)
	f.send(proto.Envelope{Kind: proto.KindEvent, Event: "account.registration", Acct: "trunk",
		Data: raw(proto.Registration{State: "registered", Code: 200})})
	f.send(proto.Envelope{Kind: proto.KindEvent, Event: "call.incoming", Call: "A",
		Data: raw(proto.Incoming{Account: "conf", Driver: "node", From: "sip:a@x"})})
	f.send(proto.Envelope{Kind: proto.KindEvent, Event: "call.joined", Call: "A",
		Data: raw(proto.CallEvent{Room: "r1", Participants: 1, Role: "speaker"})})
	s := waitSnap(t, reg, "r1", func(s Snapshot) bool { return len(s.Rooms) == 1 })
	if !reflect.DeepEqual(s.Rooms[0].Through, []string{"trunk"}) {
		t.Fatalf("Through: %v", s.Rooms[0].Through)
	}

	n := reg.Node("n1")
	done := make(chan error, 1)
	go func() { done <- n.Invite(context.Background(), "r1", "trunk", "030 1234567") }()
	cmd := f.recv()
	if cmd.Op != "room.invite" || cmd.Room != "r1" ||
		string(cmd.Data) != `{"uri":"sip:0301234567@reg.example.com","account":"trunk"}` {
		t.Fatalf("invite cmd: %+v %s", cmd, cmd.Data)
	}
	f.send(proto.Envelope{Kind: proto.KindEvent, Event: "call.outgoing", Call: "B",
		Data: raw(proto.Outgoing{Account: "trunk", Driver: "node", Room: "r1", URI: "sip:0301234567@reg.example.com"})})
	f.send(proto.Envelope{Kind: proto.KindAck, ID: cmd.ID})
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	s = waitSnap(t, reg, "B calling", func(s Snapshot) bool { return len(s.Rooms[0].Calling) == 1 })
	if c := s.Rooms[0].Calling[0]; c.From != "0301234567" || c.State != "calling" || !c.Outgoing || len(s.Rooms[0].Members) != 1 {
		t.Fatalf("calling: %+v", s.Rooms[0])
	}

	f.send(proto.Envelope{Kind: proto.KindEvent, Event: "call.answered", Call: "B", Data: raw(proto.CallEvent{})})
	f.send(proto.Envelope{Kind: proto.KindEvent, Event: "call.joined", Call: "B",
		Data: raw(proto.CallEvent{Room: "r1", Participants: 2, Role: "speaker"})})
	waitSnap(t, reg, "B in the room", func(s Snapshot) bool {
		return len(s.Rooms[0].Members) == 2 && len(s.Rooms[0].Calling) == 0
	})
	f.send(proto.Envelope{Kind: proto.KindEvent, Event: "call.ended", Call: "B",
		Data: raw(proto.CallEvent{Reason: "remote_hangup", Code: 200})})
	s = waitSnap(t, reg, "B ended", func(s Snapshot) bool { return len(s.Recent) == 1 })
	if e := s.Recent[0]; e.From != "0301234567" || !e.Outgoing || e.LastRoom != "r1" {
		t.Fatalf("ended: %+v", e)
	}

	// taken back while it rings: call.ended comes before the ack
	f.send(proto.Envelope{Kind: proto.KindEvent, Event: "call.outgoing", Call: "C",
		Data: raw(proto.Outgoing{Account: "trunk", Driver: "node", Room: "r1", URI: "sip:0302@reg.example.com"})})
	waitSnap(t, reg, "C calling", func(s Snapshot) bool { return len(s.Rooms[0].Calling) == 1 })
	c := n.Call("C")
	go func() { done <- c.Hangup(0) }()
	if cmd = f.recv(); cmd.Op != "call.hangup" || cmd.Call != "C" {
		t.Fatalf("hangup cmd: %+v", cmd)
	}
	f.send(proto.Envelope{Kind: proto.KindEvent, Event: "call.ended", Call: "C",
		Data: raw(proto.CallEvent{Reason: "canceled", Code: 487})})
	if err := <-done; err != nil {
		t.Fatalf("Hangup of a call that ended at once: %v", err)
	}
	f.send(proto.Envelope{Kind: proto.KindAck, ID: cmd.ID})

	// refused by dial_allow; an unknown account never reaches the node
	go func() { done <- n.Invite(context.Background(), "r1", "trunk", "0900 1") }()
	cmd = f.recv()
	f.send(proto.Envelope{Kind: proto.KindError, ID: cmd.ID,
		Data: raw(proto.Error{Code: "forbidden", Message: "destination not in dial_allow"})})
	if err := <-done; !errors.Is(err, ErrForbidden) {
		t.Fatalf("forbidden: %v", err)
	}
	if err := n.Invite(context.Background(), "r1", "nope", "030 1"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unknown account: %v", err)
	}
}
