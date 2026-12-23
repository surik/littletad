// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

// Package node keeps the connections of media nodes: the handshake,
// commands with their replies, and events routed to the calls they belong
// to. The node runs the scenarios of its calls; a call the node leaves to
// the control plane (driver "control_plane") runs the Handler, if there is
// one, in its own goroutine.
package node

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"

	"littletad/tad-control/internal/proto"
)

// CommandTimeout is how long a command waits for its ack.
const CommandTimeout = 5 * time.Second

// Handler runs a call: called in a new goroutine for each call.incoming.
// The call's context ends when the call ends or the node goes away.
type Handler func(ctx context.Context, c *Call)

// Config of the registry.
type Config struct {
	HeartbeatS int
	// Tokens maps node ids to their tokens. Empty: any node is accepted.
	Tokens map[string]string
	// Configure is sent to every node right after welcome, unless
	// ConfigureFor says what a node gets.
	Configure proto.Configure
	// ConfigureFor returns the configuration of the node with this id.
	ConfigureFor func(id string) proto.Configure
	// Nodes are the nodes expected to connect; the status page reports
	// the ones that are not connected.
	Nodes   []string
	Handler Handler
	// Calls keeps the ended calls; nil: they are gone after a restart.
	Calls *CallLog
}

// Registry is the set of connected nodes.
type Registry struct {
	cfg      Config
	upgrader websocket.Upgrader

	mu    sync.Mutex
	nodes map[string]*Node

	hmu    sync.Mutex
	recent []EndedCall // newest first, at most recentMax
}

// configFor is what the node with this id is configured with.
func (r *Registry) configFor(id string) proto.Configure {
	if r.cfg.ConfigureFor != nil {
		return r.cfg.ConfigureFor(id)
	}
	return r.cfg.Configure
}

// NewRegistry returns an empty registry.
func NewRegistry(cfg Config) *Registry {
	if cfg.HeartbeatS == 0 {
		cfg.HeartbeatS = 10
	}
	r := &Registry{
		cfg:   cfg,
		nodes: map[string]*Node{},
		upgrader: websocket.Upgrader{
			Subprotocols: []string{proto.Subprotocol},
			CheckOrigin:  func(*http.Request) bool { return true },
		},
	}
	if cfg.Calls != nil {
		var err error
		if r.recent, err = cfg.Calls.last(recentMax); err != nil {
			slog.Error("call log: not read", "err", err)
		}
	}
	return r
}

// Node is one connected media node.
type Node struct {
	ID        string
	Version   string
	MaxCalls  int
	Connected time.Time

	reg  *Registry
	conn *websocket.Conn
	wmu  sync.Mutex // writes

	nextID  atomic.Uint64
	pmu     sync.Mutex
	pending map[string]chan *proto.Envelope

	cmu   sync.Mutex
	calls map[string]*Call

	load    atomic.Pointer[proto.Heartbeat]
	drained atomic.Bool

	amu      sync.Mutex
	accounts map[string]accountState // by account id, from account.registration

	done chan struct{}
}

// accountState is the last registration report of an account.
type accountState struct {
	proto.Registration
	Since time.Time
}

// ServeHTTP accepts a node's control channel.
func (r *Registry) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	conn, err := r.upgrader.Upgrade(w, req, nil)
	if err != nil {
		slog.Warn("websocket upgrade", "remote", req.RemoteAddr, "err", err)
		return
	}
	if conn.Subprotocol() != proto.Subprotocol {
		closeWith(conn, proto.CloseBadProto, "subprotocol "+proto.Subprotocol+" required")
		return
	}
	n, err := r.handshake(conn)
	if err != nil {
		slog.Warn("node handshake", "remote", req.RemoteAddr, "err", err)
		return
	}
	slog.Info("node connected", "node", n.ID, "version", n.Version, "max_calls", n.MaxCalls)
	n.run()
	slog.Info("node disconnected", "node", n.ID)
}

func closeWith(conn *websocket.Conn, code int, text string) {
	_ = conn.WriteControl(websocket.CloseMessage,
		websocket.FormatCloseMessage(code, text), time.Now().Add(time.Second))
	conn.Close()
}

func (r *Registry) handshake(conn *websocket.Conn) (*Node, error) {
	conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	var env proto.Envelope
	if err := conn.ReadJSON(&env); err != nil {
		conn.Close()
		return nil, err
	}
	var h proto.Hello
	if env.Kind != proto.KindHello || json.Unmarshal(env.Data, &h) != nil || h.NodeID == "" {
		closeWith(conn, proto.CloseBadProto, "hello expected")
		return nil, errors.New("no hello")
	}
	if h.Proto != proto.Version {
		closeWith(conn, proto.CloseBadProto, fmt.Sprintf("protocol %d not supported", h.Proto))
		return nil, fmt.Errorf("protocol %d", h.Proto)
	}
	if len(r.cfg.Tokens) > 0 && r.cfg.Tokens[h.NodeID] != h.Token {
		closeWith(conn, proto.CloseBadAuth, "bad node id or token")
		return nil, fmt.Errorf("node %q: bad token", h.NodeID)
	}

	n := &Node{
		ID: h.NodeID, Version: h.Version, MaxCalls: h.Capacity.MaxCalls,
		Connected: time.Now(), reg: r, conn: conn,
		pending:  map[string]chan *proto.Envelope{},
		calls:    map[string]*Call{},
		accounts: map[string]accountState{},
		done:     make(chan struct{}),
	}
	if len(h.Calls) > 0 {
		// Calls from before a reconnect. The ones the control plane drove
		// lost their handler with the previous connection.
		for i := range h.Calls {
			if h.Calls[i].Call != "" {
				n.calls[h.Calls[i].Call] = liveCall(n, &h.Calls[i])
			}
		}
		slog.Info("calls survived the reconnect", "node", n.ID, "calls", len(h.Calls))
	}

	r.mu.Lock()
	old := r.nodes[n.ID]
	r.nodes[n.ID] = n
	r.mu.Unlock()
	if old != nil {
		closeWith(old.conn, proto.CloseReplaced, "replaced by a new connection")
	}

	conn.SetReadDeadline(time.Time{})
	if err := n.send(&proto.Envelope{Kind: proto.KindWelcome,
		Data: mustJSON(proto.Welcome{Proto: proto.Version, HeartbeatS: r.cfg.HeartbeatS})}); err != nil {
		return nil, err
	}
	return n, nil
}

func mustJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

func (n *Node) send(env *proto.Envelope) error {
	n.wmu.Lock()
	defer n.wmu.Unlock()
	n.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	return n.conn.WriteJSON(env)
}

func (n *Node) run() {
	hb := time.Duration(n.reg.cfg.HeartbeatS) * time.Second
	n.conn.SetReadDeadline(time.Now().Add(3 * hb))
	n.conn.SetPingHandler(func(data string) error {
		n.conn.SetReadDeadline(time.Now().Add(3 * hb))
		n.wmu.Lock()
		defer n.wmu.Unlock()
		return n.conn.WriteControl(websocket.PongMessage, []byte(data), time.Now().Add(time.Second))
	})

	// configure in the background: the reader below delivers the ack
	go func() {
		if err := n.command(context.Background(), "node.configure", "", n.reg.configFor(n.ID)); err != nil {
			slog.Error("configure", "node", n.ID, "err", err)
		}
	}()

	for {
		var env proto.Envelope
		if err := n.conn.ReadJSON(&env); err != nil {
			break
		}
		n.conn.SetReadDeadline(time.Now().Add(3 * hb))
		n.dispatch(&env)
	}

	close(n.done)
	n.conn.Close()
	n.reg.mu.Lock()
	if n.reg.nodes[n.ID] == n {
		delete(n.reg.nodes, n.ID)
	}
	n.reg.mu.Unlock()
	n.cmu.Lock()
	for _, c := range n.calls {
		c.end()
	}
	n.calls = map[string]*Call{}
	n.cmu.Unlock()
}

func (n *Node) dispatch(env *proto.Envelope) {
	switch env.Kind {
	case proto.KindAck, proto.KindError:
		n.pmu.Lock()
		ch := n.pending[env.ID]
		delete(n.pending, env.ID)
		n.pmu.Unlock()
		if ch != nil {
			ch <- env
		}
	case proto.KindEvent:
		n.event(env)
	case proto.KindHeartbeat:
		var hb proto.Heartbeat
		if json.Unmarshal(env.Data, &hb) == nil {
			n.load.Store(&hb)
		}
	default:
		slog.Warn("ignored message", "node", n.ID, "kind", env.Kind)
	}
}

func (n *Node) event(env *proto.Envelope) {
	if env.Event == "call.incoming" {
		var in proto.Incoming
		if err := json.Unmarshal(env.Data, &in); err != nil || env.Call == "" {
			slog.Warn("bad call.incoming", "node", n.ID, "err", err)
			return
		}
		c := newCall(n, env.Call, &in)
		n.cmu.Lock()
		n.calls[c.ID] = c
		n.cmu.Unlock()
		if in.Driver == "node" || n.reg.cfg.Handler == nil {
			return // the node drives it; its events keep the status
		}
		go func() {
			defer func() {
				if p := recover(); p != nil {
					slog.Error("scenario panic", "call", c.ID, "panic", fmt.Sprint(p))
				}
			}()
			n.reg.cfg.Handler(c.ctx, c)
		}()
		return
	}
	switch env.Event {
	case "call.outgoing":
		var out proto.Outgoing
		if err := json.Unmarshal(env.Data, &out); err != nil || env.Call == "" {
			slog.Warn("bad call.outgoing", "node", n.ID, "err", err)
			return
		}
		c := newCall(n, env.Call, &proto.Incoming{Account: out.Account, Driver: out.Driver})
		c.Invited = &out
		n.cmu.Lock()
		n.calls[c.ID] = c
		n.cmu.Unlock()
		return
	case "account.registration":
		var r proto.Registration
		if json.Unmarshal(env.Data, &r) != nil || env.Acct == "" {
			slog.Warn("bad account.registration", "node", n.ID)
			return
		}
		slog.Info("account "+r.State, "node", n.ID, "account", env.Acct, "code", r.Code)
		n.amu.Lock()
		n.accounts[env.Acct] = accountState{r, time.Now()}
		n.amu.Unlock()
		return
	case "node.drained":
		slog.Info("node drained", "node", n.ID)
		n.drained.Store(true)
		return
	}
	if env.Call == "" {
		slog.Info("event", "node", n.ID, "event", env.Event)
		return
	}
	n.cmu.Lock()
	c := n.calls[env.Call]
	if env.Event == "call.ended" {
		delete(n.calls, env.Call)
	}
	n.cmu.Unlock()
	var data proto.CallEvent
	_ = json.Unmarshal(env.Data, &data)
	if c == nil && env.Event == "call.ended" && data.CDR != nil {
		// it ended while the node was not connected; the node kept this
		c = pastCall(n, env.Call, data.CDR)
	}
	if c == nil {
		return
	}
	c.observe(env.Event, &data)
	c.deliver(Event{Name: env.Event, CallEvent: data})
	if env.Event == "call.ended" {
		n.reg.ended(n.ID, c, &data)
		c.end()
	}
}

// Drain asks the node to take no new calls (protocol.md 3.2); it reports
// node.drained when its last call has ended.
func (n *Node) Drain(ctx context.Context) error {
	return n.command(ctx, "node.drain", "", nil)
}

// Node returns a connected node by id, or nil.
func (r *Registry) Node(id string) *Node {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.nodes[id]
}

// Reconfigure sends node.configure again to the connected nodes, all of
// them or the one with id only, after their configuration changed. It
// returns the nodes that took it and the refusals by node.
func (r *Registry) Reconfigure(ctx context.Context, id string) (ok []string, refused map[string]error) {
	r.mu.Lock()
	var nodes []*Node
	for _, n := range r.nodes {
		if id == "" || n.ID == id {
			nodes = append(nodes, n)
		}
	}
	r.mu.Unlock()
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].ID < nodes[j].ID })
	refused = map[string]error{}
	for _, n := range nodes {
		if err := n.command(ctx, "node.configure", "", r.configFor(n.ID)); err != nil {
			refused[n.ID] = err
			continue
		}
		ok = append(ok, n.ID)
	}
	slog.Info("reconfigured", "nodes", ok, "refused", len(refused))
	return ok, refused
}

// Call returns a live call on the node by id, or nil.
func (n *Node) Call(id string) *Call {
	n.cmu.Lock()
	defer n.cmu.Unlock()
	return n.calls[id]
}

// RoomCalls returns the live calls on the node that are in room.
func (n *Node) RoomCalls(room string) []*Call {
	n.cmu.Lock()
	calls := make([]*Call, 0, len(n.calls))
	for _, c := range n.calls {
		calls = append(calls, c)
	}
	n.cmu.Unlock()
	var in []*Call
	for _, c := range calls {
		if c.state().Room == room {
			in = append(in, c)
		}
	}
	return in
}

// EndRoom hangs up every call in the room, one after another: the node has
// no command that closes a room it did not open for the control plane. It
// returns how many calls it hung up, and the first error.
func (n *Node) EndRoom(room string) (int, error) {
	var first error
	done := 0
	for _, c := range n.RoomCalls(room) {
		if err := c.Hangup(0); err != nil {
			if first == nil {
				first = err
			}
			continue
		}
		done++
	}
	return done, first
}

// Invite has the node call to (a phone number or a SIP URI) through one of
// its accounts and put whoever answers into room. It returns once the node
// has started the call; the rest comes as events.
func (n *Node) Invite(ctx context.Context, room, account, to string) error {
	var acc *proto.Account
	for _, a := range n.reg.configFor(n.ID).Accounts {
		if a.Account == account {
			acc = &a
			break
		}
	}
	if acc == nil {
		return fmt.Errorf("%w: no account %q on node %s", ErrInvalid, account, n.ID)
	}
	uri, err := dialURI(acc, to)
	if err != nil {
		return err
	}
	err = n.send1(ctx, &proto.Envelope{Op: "room.invite", Room: room,
		Data: mustJSON(proto.Invite{URI: uri, Account: account})})
	var e *proto.Error
	if errors.As(err, &e) && e.Code == "forbidden" {
		return fmt.Errorf("%w: node %s may not call %s; dial_allow in its Config says which numbers it may call",
			ErrForbidden, n.ID, uri)
	}
	return err
}

// command sends a command for the node or one of its calls and waits for
// its reply.
func (n *Node) command(ctx context.Context, op, call string, data any) error {
	env := &proto.Envelope{Op: op, Call: call}
	if data != nil {
		env.Data = mustJSON(data)
	}
	return n.send1(ctx, env)
}

// send1 sends the command env (its id is set here) and waits for its reply.
func (n *Node) send1(ctx context.Context, env *proto.Envelope) error {
	op := env.Op
	id := "c-" + strconv.FormatUint(n.nextID.Add(1), 10)
	env.Kind, env.ID = proto.KindCmd, id
	ch := make(chan *proto.Envelope, 1)
	n.pmu.Lock()
	n.pending[id] = ch
	n.pmu.Unlock()
	defer func() {
		n.pmu.Lock()
		delete(n.pending, id)
		n.pmu.Unlock()
	}()

	if err := n.send(env); err != nil {
		return err
	}
	t := time.NewTimer(CommandTimeout)
	defer t.Stop()
	select {
	case r := <-ch:
		if r.Kind == proto.KindError {
			var e proto.Error
			_ = json.Unmarshal(r.Data, &e)
			return &e
		}
		return nil
	case <-t.C:
		return fmt.Errorf("%s: no reply in %v", op, CommandTimeout)
	case <-n.done:
		return errors.New("node disconnected")
	case <-ctx.Done():
		return ctx.Err()
	}
}
