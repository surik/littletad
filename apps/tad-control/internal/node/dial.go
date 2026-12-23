// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

package node

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"littletad/tad-control/internal/proto"
)

var (
	// ErrInvalid: a request that makes no sense, whatever the node says.
	ErrInvalid = errors.New("bad request")
	// ErrForbidden: the node's dial_allow does not let it call there.
	ErrForbidden = errors.New("not allowed")
)

var (
	numberRe = regexp.MustCompile(`^\+?[0-9*#]{1,32}$`)
	uriRe    = regexp.MustCompile(`^sips?:[^\s<>"]+$`)
	// what people put between the digits of a number
	spacing = strings.NewReplacer(" ", "", "\u00a0", "", "-", "", "/", "", ".", "", "(", "", ")", "")
)

// dialURI is the SIP URI that calls to, a phone number as people write it
// or a SIP URI, through an account. A number is sent as it was written,
// national or with +, without its spacing: the provider knows its own
// customers' numbers. It goes to the registrar, the one address known to
// take the account's requests, or to the account's domain when an outbound
// proxy finds the way.
func dialURI(a *proto.Account, to string) (string, error) {
	to = strings.TrimSpace(to)
	if uriRe.MatchString(to) {
		return to, nil
	}
	num := to
	if strings.HasPrefix(num, "+") || strings.HasPrefix(num, "00") {
		num = strings.Replace(num, "(0)", "", 1) // +49 (0)30 …: not dialled
	}
	num = spacing.Replace(num)
	if !numberRe.MatchString(num) {
		return "", fmt.Errorf("%w: %q is not a phone number or a SIP URI", ErrInvalid, to)
	}
	host := a.Domain
	if a.OutboundProxy == "" && a.Registrar != "" {
		host = strings.TrimPrefix(strings.TrimPrefix(a.Registrar, "sips:"), "sip:")
	}
	return "sip:" + strings.ReplaceAll(num, "#", "%23") + "@" + host, nil
}

// peerOf is the number or user of a SIP URI, as the page shows it; a URI
// that is not a number stays whole.
func peerOf(uri string) string {
	_, rest, _ := strings.Cut(uri, ":")
	user, _, ok := strings.Cut(rest, "@")
	user = strings.ReplaceAll(user, "%23", "#")
	if ok && numberRe.MatchString(user) {
		return user
	}
	return uri
}

// dialAccounts are the accounts that can call out now: registered ones.
func dialAccounts(accounts []AccountStatus) []string {
	var out []string
	for _, a := range accounts {
		if a.State == "registered" {
			out = append(out, a.ID)
		}
	}
	return out
}
