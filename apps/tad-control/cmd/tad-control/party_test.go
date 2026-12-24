// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"strings"
	"testing"

	"littletad/tad-control/internal/voicemail"
)

func TestPartyOf(t *testing.T) {
	for from, want := range map[string][2]string{ // name, address
		"<sip:+4930123456@192.0.2.10>":                  {"", "+4930123456"},
		"<sip:+4930123456@sipgate.example>;tag=a73k":    {"", "+4930123456"},
		"sip:**71@speedport.ip":                         {"", "**71"},
		"sip:%2371@speedport.ip;user=phone":             {"", "#71"},
		"<tel:+49-30-123456>":                           {"", "+49-30-123456"},
		"0301234567":                                    {"", "0301234567"},
		"<sip:anna@example.com>":                        {"", "anna@example.com"},
		"<sips:anna@example.com:5061;transport=tls>":    {"", "anna@example.com:5061"},
		"sip:anna:secret@[2001:db8::1]:5060":            {"", "anna@[2001:db8::1]:5060"},
		"<sip:4anna@example.com>":                       {"", "4anna@example.com"},
		`"Anna" <sip:anna@example.com>`:                 {"Anna", "anna@example.com"},
		`"A \"B\" <sip:c@d>" <sip:anna@example.com>`:    {`A "B" <sip:c@d>`, "anna@example.com"},
		"Anna Lee <sip:+4930123456@192.0.2.10>":         {"Anna Lee", "+4930123456"},
		`"+4930123456" <sip:+4930123456@192.0.2.10>`:    {"", "+4930123456"},
		`"anna" <sip:anna@example.com>`:                 {"", "anna@example.com"},
		`"Anonymous" <sip:anonymous@anonymous.invalid>`: {"", "anonymous"},
		"<sip:192.0.2.10>":                              {"", "192.0.2.10"},
		"anna":                                          {"", "anna"},
		"":                                              {"", "unknown caller"},
		"<":                                             {"", "<"},
	} {
		if p := partyOf(from); p.Name != want[0] || p.Addr != want[1] || p.Full != from {
			t.Errorf("%s: %+v", from, p)
		}
	}
}

func TestCallerOf(t *testing.T) {
	for _, c := range []struct{ from, caller, want string }{
		{"<sip:030123456@192.0.2.10>", "+4930123456", "+4930123456"},
		{"<sip:anna@example.com>", "anna", "anna@example.com"},
		{`"Anna" <sip:030123456@192.0.2.10>`, "+4930123456", "Anna (+4930123456)"},
		{"", "+4930123456", "+4930123456"}, // a node without from
		{"", "", "unknown caller"},
	} {
		if p := callerOf(voicemail.Message{From: c.from, Caller: c.caller}); p.String() != c.want {
			t.Errorf("%+v: %s", c, p)
		}
	}
}

// The page: the name and the address, all of it in the tooltip, no markup
// from a caller.
func TestPartyOnPage(t *testing.T) {
	var b strings.Builder
	if err := statusPage.ExecuteTemplate(&b, "party", partyOf(`"<b>Anna" <sip:anna@example.com>`)); err != nil {
		t.Fatal(err)
	}
	if s := b.String(); !strings.Contains(s, "&lt;b&gt;Anna") || !strings.Contains(s, ">anna@example.com<") ||
		!strings.Contains(s, "&lt;sip:anna@example.com&gt;\"") || strings.Contains(s, "<b>") {
		t.Error(s)
	}
}
