// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

package node

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"littletad/tad-control/internal/proto"
)

// Event is a call event delivered to the call's scenario.
type Event struct {
	Name string // call.answered, call.dtmf, call.play_done, …
	proto.CallEvent
}

// Call is one call on a node, as seen by its scenario. Methods send a
// command and return once the node has accepted it (or refused it).
type Call struct {
	ID       string
	Incoming *proto.Incoming
	Invited  *proto.Outgoing // a call the node made into a room, else nil
	Started  time.Time

	node   *Node
	ctx    context.Context
	cancel context.CancelFunc

	// Events receives the call's events in order; it is closed after
	// call.ended or when the node goes away.
	Events chan Event

	once sync.Once
	mu   sync.Mutex
	gone bool

	smu sync.Mutex
	st  callState
}

func newCall(n *Node, id string, in *proto.Incoming) *Call {
	ctx, cancel := context.WithCancel(context.Background())
	return &Call{
		ID: id, Incoming: in, Started: time.Now(),
		node: n, ctx: ctx, cancel: cancel,
		Events: make(chan Event, 256),
	}
}

func msTime(ms int64) time.Time {
	if ms <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms)
}

// liveCall is a call the node had when it connected.
func liveCall(n *Node, l *proto.LiveCall) *Call {
	c := newCall(n, l.Call, &proto.Incoming{Account: l.Account, Line: l.Line,
		Called: l.Called, Caller: l.Caller, Ext: l.Ext, Driver: l.Driver,
		From: l.From, Remote: l.Remote})
	if l.CreatedAt > 0 {
		c.Started = msTime(l.CreatedAt)
	}
	if l.URI != "" {
		c.Invited = &proto.Outgoing{Account: l.Account, Driver: l.Driver, URI: l.URI, Room: l.InvitedTo}
	}
	c.st.Answered = msTime(l.AnsweredAt)
	c.st.Block, c.st.BlockType = l.Block, l.BlockType
	if l.Room != "" {
		c.st.Room, c.st.LastRoom, c.st.Role, c.st.Muted = l.Room, l.Room, l.Role, l.Muted
		c.st.Waiting = l.Waiting
		c.st.Joined = time.Now() // when it really did, the node does not say
	}
	return c
}

// pastCall is a call only its end is known of.
func pastCall(n *Node, id string, r *proto.CDR) *Call {
	c := newCall(n, id, &proto.Incoming{Account: r.Account, Line: r.Line,
		Called: r.Called, From: r.From})
	if r.CreatedAt > 0 {
		c.Started = msTime(r.CreatedAt)
	}
	if r.A.URI != "" {
		c.Invited = &proto.Outgoing{Account: r.Account, URI: r.A.URI, Room: r.Room}
	}
	return c
}

func (c *Call) deliver(ev Event) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gone {
		return
	}
	select {
	case c.Events <- ev:
	default:
		slog.Warn("event queue full, dropped", "call", c.ID, "event", ev.Name)
	}
}

func (c *Call) end() {
	c.once.Do(func() {
		c.mu.Lock()
		c.gone = true
		close(c.Events)
		c.mu.Unlock()
		c.cancel()
	})
}

func (c *Call) do(op string, data any) error {
	err := c.node.command(c.ctx, op, c.ID, data)
	if err != nil && c.ctx.Err() == nil {
		slog.Warn("command failed", "call", c.ID, "op", op, "err", err)
	}
	return err
}

// Ring sends 180 Ringing.
func (c *Call) Ring() error { return c.do("call.ring", nil) }

// Progress sends 183 with early media.
func (c *Call) Progress() error { return c.do("call.progress", nil) }

// Answer sends 200 OK.
func (c *Call) Answer() error { return c.do("call.answer", nil) }

// Hangup ends the call; code is used before answer (0: the node's default).
func (c *Call) Hangup(code int) error {
	type args struct {
		Code int `json:"code,omitempty"`
	}
	err := c.do("call.hangup", args{code})
	if errors.Is(err, context.Canceled) {
		// call.ended came before the ack (an unanswered call ends at once)
		// and ended our wait: that is what was asked for, unless the node
		// went away
		select {
		case <-c.node.done:
		default:
			return nil
		}
	}
	return err
}

// Transfer sends a REFER to uri.
func (c *Call) Transfer(uri string) error {
	err := c.do("call.transfer", map[string]string{"uri": uri})
	if err == nil {
		c.update(func(s *callState) { s.Transferred = uri })
	}
	return err
}

// PlayOpts are the options of Play.
type PlayOpts struct {
	Leg  string // "a" (default) or "b"
	Loop bool
	Tag  string
}

// Play plays files one after another.
func (c *Call) Play(files []string, o PlayOpts) error {
	type args struct {
		Files []string `json:"files"`
		Leg   string   `json:"leg,omitempty"`
		Loop  bool     `json:"loop,omitempty"`
		Tag   string   `json:"tag,omitempty"`
	}
	err := c.do("call.play", args{files, o.Leg, o.Loop, o.Tag})
	if err == nil && o.Leg != "b" {
		c.update(func(s *callState) { s.Playing, s.PlayTag, s.PlayLoop = files, o.Tag, o.Loop })
	}
	return err
}

// PlayStop stops the playback on a leg ("" is the A leg).
func (c *Call) PlayStop(leg string) error {
	type args struct {
		Leg string `json:"leg,omitempty"`
	}
	err := c.do("call.play_stop", args{leg})
	if err == nil && leg != "b" {
		c.update(func(s *callState) { s.Playing = nil })
	}
	return err
}

// Tone plays a named tone ("ringback", "busy", "congestion").
func (c *Call) Tone(name string, loop bool) error {
	err := c.do("call.tone", map[string]any{"tone": name, "loop": loop})
	if err == nil {
		c.update(func(s *callState) { s.Tone = name })
	}
	return err
}

// ToneStop stops the tone.
func (c *Call) ToneStop() error {
	err := c.do("call.tone_stop", nil)
	if err == nil {
		c.update(func(s *callState) { s.Tone = "" })
	}
	return err
}

// Dial calls uri as the B leg and bridges it when it answers.
func (c *Call) Dial(uri string) error {
	err := c.do("call.dial", map[string]string{"uri": uri})
	if err == nil {
		c.update(func(s *callState) { s.Dialed, s.Bridged = uri, false })
	}
	return err
}

// DialCancel drops the B leg.
func (c *Call) DialCancel() error { return c.do("call.dial_cancel", nil) }

// Join puts the call into a room.
func (c *Call) Join(room string) error {
	return c.do("call.join", map[string]string{"room": room})
}

// Mute mutes or unmutes the call in its room. The node accepts it for
// node-driven calls too.
func (c *Call) Mute(muted bool) error {
	err := c.do("call.mute", map[string]bool{"muted": muted})
	if err == nil {
		c.update(func(s *callState) { s.Muted = muted })
	}
	return err
}

// Context ends when the call ends.
func (c *Call) Context() context.Context { return c.ctx }
