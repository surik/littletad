// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"net/url"
	"regexp"
	"strings"

	"littletad/tad-control/internal/voicemail"
)

// party is the other side of a call, as the page shows it.
type party struct {
	Name string // what they call themselves, if anything: anybody can say anything
	Addr string // the number, or user@host
	Full string // the address as SIP has it
}

func (p party) String() string {
	if p.Name == "" {
		return p.Addr
	}
	return p.Name + " (" + p.Addr + ")"
}

// phoneNumber is a user part that says it all without the host, which is
// then only the router or the provider: digits, or a router's **71.
var phoneNumber = regexp.MustCompile(`^\+?[0-9*#]([0-9*#.()-]*[0-9*#])?$`)

// partyOf reads a From header, `"Name" <sip:user@host>;tag=…`, a bare URI or
// a number. Whatever it cannot read it gives back as it is.
func partyOf(from string) party {
	p := party{Full: from}
	uri := strings.TrimSpace(from)
	if i := strings.LastIndex(uri, "<"); i >= 0 {
		if name := strings.TrimSpace(uri[:i]); len(name) > 1 && name[0] == '"' && name[len(name)-1] == '"' {
			p.Name = strings.TrimSpace(unescape.Replace(name[1 : len(name)-1]))
		} else {
			p.Name = name
		}
		uri, _, _ = strings.Cut(uri[i+1:], ">")
	}
	if scheme, rest, ok := strings.Cut(uri, ":"); ok {
		switch strings.ToLower(scheme) {
		case "sip", "sips", "tel":
			uri = rest
		}
	}
	user, host := "", uri
	if i := strings.LastIndex(uri, "@"); i >= 0 {
		user, host = uri[:i], uri[i+1:]
		user, _, _ = strings.Cut(user, ":") // a password
	}
	if i := strings.IndexAny(host, ";?"); i >= 0 { // parameters, headers
		host = host[:i]
	}
	if u, err := url.PathUnescape(user); err == nil { // %23 is #
		user = u
	}
	switch {
	case user == "":
		p.Addr = host
	case phoneNumber.MatchString(user):
		p.Addr = user
	case strings.EqualFold(host, "anonymous.invalid"): // RFC 3323: a withheld number
		p.Name, p.Addr = "", "anonymous"
	default:
		p.Addr = user + "@" + host
	}
	if p.Addr == "" {
		p.Addr = strings.TrimSpace(from)
	}
	if p.Addr == "" {
		p.Addr = "unknown caller"
	}
	if p.Name == p.Addr || p.Name == user {
		p.Name = ""
	}
	return p
}

var unescape = strings.NewReplacer(`\\`, `\`, `\"`, `"`)

// callerOf is who left a message. Caller is the user part alone, a number
// in the form of the account's lines (+49… for 0…); messages of nodes up to
// 0.1.0 have nothing else.
func callerOf(m voicemail.Message) party {
	if m.From == "" {
		return partyOf(m.Caller)
	}
	p := partyOf(m.From)
	if phoneNumber.MatchString(p.Addr) && m.Caller != "" {
		p.Addr = m.Caller
	}
	return p
}
