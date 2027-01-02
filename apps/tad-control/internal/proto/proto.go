// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

// Package proto has the message types of the node control protocol
// (docs/protocol.md): an envelope with the target id at the top level and
// everything else in data.
package proto

import "encoding/json"

// Version is the protocol version this control plane speaks.
const Version = 1

// Subprotocol is the WebSocket subprotocol of the control channel.
const Subprotocol = "tad-control.1"

// Message kinds.
const (
	KindHello     = "hello"
	KindWelcome   = "welcome"
	KindCmd       = "cmd"
	KindAck       = "ack"
	KindError     = "error"
	KindEvent     = "event"
	KindHeartbeat = "heartbeat"
)

// Close codes sent by the control plane.
const (
	CloseBadAuth   = 4001
	CloseBadProto  = 4002
	CloseReplaced  = 4003
	CloseGoingAway = 1001
)

// Envelope is one message on the control channel.
type Envelope struct {
	Kind  string          `json:"kind"`
	ID    string          `json:"id,omitempty"`
	Op    string          `json:"op,omitempty"`
	Event string          `json:"event,omitempty"`
	Seq   uint64          `json:"seq,omitempty"`
	TS    int64           `json:"ts,omitempty"`
	Call  string          `json:"call,omitempty"`
	Room  string          `json:"room,omitempty"`
	Rec   string          `json:"recording,omitempty"`
	Strm  string          `json:"stream,omitempty"`
	Acct  string          `json:"account,omitempty"`
	Data  json.RawMessage `json:"data,omitempty"`
}

// Hello is the data of the node's first message.
type Hello struct {
	Proto    int    `json:"proto"`
	NodeID   string `json:"node_id"`
	Token    string `json:"token"`
	Version  string `json:"version"`
	Capacity struct {
		MaxCalls int `json:"max_calls"`
	} `json:"capacity"`
	Calls []LiveCall `json:"calls"`
	// Files: FilesRemote if the node shares no directories with us; else
	// "shared", or empty from an older node
	Files string `json:"files,omitempty"`
}

// FilesRemote: sounds and recordings go over HTTP (docs/protocol.md 3.5).
const FilesRemote = "remote"

// SoundFile is one of the owner's sounds, for a node that loads them.
type SoundFile struct {
	File   string `json:"file"`
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
}

// SoundsLoaded is the data of node.sounds.
type SoundsLoaded struct {
	Files   int `json:"files"`
	Missing []struct {
		File  string `json:"file"`
		Error string `json:"error"`
	} `json:"missing"`
}

// LiveCall is a call that was on the node when it connected.
type LiveCall struct {
	Call       string `json:"call"`
	Account    string `json:"account"`
	Driver     string `json:"driver"`
	State      string `json:"state"`
	Line       string `json:"line,omitempty"`
	Called     string `json:"called,omitempty"`
	Caller     string `json:"caller,omitempty"`
	Ext        string `json:"ext,omitempty"`
	From       string `json:"from,omitempty"`
	Remote     string `json:"remote,omitempty"`
	URI        string `json:"uri,omitempty"`         // a call the node made
	InvitedTo  string `json:"invited_to,omitempty"`  // the room that call is for
	CreatedAt  int64  `json:"created_at,omitempty"`  // ms since the epoch
	AnsweredAt int64  `json:"answered_at,omitempty"` // the same
	Room       string `json:"room,omitempty"`
	Role       string `json:"role,omitempty"`
	Waiting    bool   `json:"waiting,omitempty"` // for the host of the room
	Muted      bool   `json:"muted,omitempty"`
	Block      string `json:"block,omitempty"`
	BlockType  string `json:"block_type,omitempty"`
}

// Welcome is the data of the reply to hello.
type Welcome struct {
	Proto      int `json:"proto"`
	HeartbeatS int `json:"heartbeat_s"`
}

// Error is the data of an error reply.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

// Heartbeat is the data of a load report.
type Heartbeat struct {
	Calls      int      `json:"calls"`
	Rooms      int      `json:"rooms"`
	Streams    int      `json:"streams"`
	Recordings int      `json:"recordings"`
	Waiting    int      `json:"waiting,omitempty"` // recordings not sent to us yet (FilesRemote)
	CPU        *float64 `json:"cpu,omitempty"`     // absent where not measured
	Draining   bool     `json:"draining"`
}

// Registration is the data of account.registration (target: account).
type Registration struct {
	State    string `json:"state"` // registered, failed, unregistered
	Code     int    `json:"code"`
	ExpiresS int    `json:"expires_s,omitempty"`
}

// Incoming is the data of call.incoming.
type Incoming struct {
	Account    string              `json:"account"`
	Line       string              `json:"line,omitempty"`   // the line, if the account has lines
	Called     string              `json:"called,omitempty"` // the number called, canonical
	Caller     string              `json:"caller,omitempty"` // the caller's, canonical
	Ext        string              `json:"ext,omitempty"`    // what follows the line's prefix
	Driver     string              `json:"driver"`           // "node" or "control_plane"
	From       string              `json:"from"`
	To         string              `json:"to"`
	RequestURI string              `json:"request_uri"`
	Headers    map[string][]string `json:"headers"`
	Remote     string              `json:"remote"`
}

// Outgoing is the data of call.outgoing: a call the node made to somebody
// it is to put into a room (room.invite).
type Outgoing struct {
	Account string `json:"account"`
	Driver  string `json:"driver"`
	URI     string `json:"uri"`
	Room    string `json:"room"`
}

// Invite is the data of room.invite.
type Invite struct {
	URI      string `json:"uri"`
	Account  string `json:"account"`
	TimeoutS int    `json:"timeout_s,omitempty"`
}

// Header returns the first value of an INVITE header, by exact name or
// case-insensitively.
func (in *Incoming) Header(name string) string {
	if v := in.Headers[name]; len(v) > 0 {
		return v[0]
	}
	for k, v := range in.Headers {
		if len(v) > 0 && equalFold(k, name) {
			return v[0]
		}
	}
	return ""
}

func equalFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		x, y := a[i], b[i]
		if 'A' <= x && x <= 'Z' {
			x += 'a' - 'A'
		}
		if 'A' <= y && y <= 'Z' {
			y += 'a' - 'A'
		}
		if x != y {
			return false
		}
	}
	return true
}

// Event data of the other call events; unused fields stay zero.
type CallEvent struct {
	Digit        string `json:"digit,omitempty"`
	Method       string `json:"method,omitempty"`
	Leg          string `json:"leg,omitempty"`
	Tag          string `json:"tag,omitempty"`
	Code         int    `json:"code,omitempty"`
	Reason       string `json:"reason,omitempty"`
	Room         string `json:"room,omitempty"`
	Participants int    `json:"participants,omitempty"`
	Role         string `json:"role,omitempty"`    // call.joined: speaker, listener or host
	Waiting      bool   `json:"waiting,omitempty"` // call.joined: for the host
	Muted        *bool  `json:"muted,omitempty"`   // call.joined
	Block        string `json:"block,omitempty"`   // call.block
	Type         string `json:"type,omitempty"`    // call.block: the block's type
	CDR          *CDR   `json:"cdr,omitempty"`
}

// CDR is the call detail record in call.ended.
type CDR struct {
	Account   string `json:"account"`
	Line      string `json:"line,omitempty"`
	Called    string `json:"called,omitempty"`
	From      string `json:"from,omitempty"`
	Room      string `json:"room,omitempty"` // the last one it was in
	NoMessage string `json:"no_message,omitempty"`
	CreatedAt int64  `json:"created_at"`
	A         Leg    `json:"a"`
	B         *Leg   `json:"b,omitempty"`
}

// Leg times in a CDR, ms since the epoch.
type Leg struct {
	URI        string `json:"uri,omitempty"`
	StartedAt  int64  `json:"started_at,omitempty"`
	AnsweredAt int64  `json:"answered_at,omitempty"`
	EndedAt    int64  `json:"ended_at"`
	Code       int    `json:"code,omitempty"`
}

// Configure is the data of node.configure (the parts this version sends).
// It is declarative: accounts not listed are removed from the node.
type Configure struct {
	Accounts          []Account `json:"accounts"`
	Codecs            []string  `json:"codecs,omitempty"`
	DTMFMethods       []string  `json:"dtmf_methods,omitempty"`
	MaxCalls          int       `json:"max_calls,omitempty"`
	DialAllow         []string  `json:"dial_allow"`
	IncomingTimeoutMS int       `json:"incoming_timeout_ms,omitempty"`
	Fallback          *Fallback `json:"fallback,omitempty"`
	Rooms             []Room    `json:"rooms,omitempty"`
	// Sounds are all the node is to have; nil: as they are. Only for a node
	// with FilesRemote.
	Sounds []SoundFile `json:"sounds,omitzero"`
}

// Room is a conference room callers find by its PIN.
type Room struct {
	Room      string `json:"room"`           // its id, in scenarios and events
	Name      string `json:"name,omitempty"` // for people
	PIN       string `json:"pin"`
	ListenPIN string `json:"listen_pin,omitempty"`       // whoever has this one is not heard
	Max       int    `json:"max_participants,omitempty"` // 0: what the node is set to

	HostPIN      string `json:"host_pin,omitempty"`
	WaitForHost  bool   `json:"wait_for_host,omitempty"`    // music until a host is there
	Record       bool   `json:"record,omitempty"`           // callers are told before they join
	EndAfterHost *int   `json:"end_after_host_s,omitempty"` // seconds; nil: it goes on without
}

// Title is the name of the room, or its id without one.
func (r Room) Title() string {
	if r.Name != "" {
		return r.Name
	}
	return r.Room
}

// Account is a SIP account the node answers for (and registers, with a
// registrar). With a Scenario (docs/scenario.md) the node drives its
// calls and reports them; without one the control plane drives them.
type Account struct {
	Account       string          `json:"account"`
	User          string          `json:"user"`
	Domain        string          `json:"domain"`
	Registrar     string          `json:"registrar,omitempty"`
	AuthUser      string          `json:"auth_user,omitempty"`
	Password      string          `json:"password,omitempty"`
	Transport     string          `json:"transport,omitempty"`
	ExpiresS      int             `json:"expires_s,omitempty"`
	OutboundProxy string          `json:"outbound_proxy,omitempty"`
	DTMFMethods   []string        `json:"dtmf_methods,omitempty"`
	Driver        string          `json:"driver,omitempty"` // default: node with a scenario
	Scenario      json.RawMessage `json:"scenario,omitempty"`
	// ScenarioName is the scenario's file name without ".json", and
	// ScenarioFile its path, for the status page; not sent to the node.
	ScenarioName string `json:"-"`
	ScenarioFile string `json:"-"`
	// CountryCode ("49") lets numbers be written in national form; empty:
	// they are compared as written.
	CountryCode string `json:"country_code,omitempty"`
	// AllowFrom: where calls may come from: "registrar", IPv4 addresses and
	// networks. None, or "any" alone: from anywhere. An empty list is sent,
	// for the node to refuse.
	AllowFrom []string `json:"allow_from,omitzero"`
	// Lines: which numbers the account answers, each with a scenario of
	// its own. Without lines the account is one line, for its user.
	Lines []Line `json:"lines,omitempty"`
	// PublicNumber is what people call to reach the account, if calls come
	// to an internal number ("**71" behind a router). For the page and
	// invitations; the node ignores it.
	PublicNumber string `json:"public_number,omitempty"`
}

// Line is a part of an account that answers some of its numbers.
type Line struct {
	Line     string          `json:"line,omitempty"`
	Numbers  []string        `json:"numbers,omitempty"`
	Prefixes []string        `json:"prefixes,omitempty"` // the rest of the number is "ext"
	Any      bool            `json:"any,omitempty"`      // every number no other line has
	Driver   string          `json:"driver,omitempty"`
	Scenario json.RawMessage `json:"scenario,omitempty"`
	// ScenarioName, ScenarioFile: as for Account.
	ScenarioName string `json:"-"`
	ScenarioFile string `json:"-"`
}

// Fallback says what the node does with a call the control plane cannot take.
type Fallback struct {
	Action string `json:"action"`
	Code   int    `json:"code,omitempty"`
}
