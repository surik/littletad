// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

// Package config reads the control plane's accounts file: the accounts it
// sends nodes in node.configure, each with the scenario the node runs on
// its calls (docs/scenario.md).
//
//	{"dial_allow": ["^sip:"],
//	 "nodes": {"home": {"accounts": [
//	   {"account": "menu", "user": "menu", "domain": "example.com",
//	    "scenario": "menu.json"}]}}}
//
// Accounts belong to nodes, by node id; a node that is not listed gets
// none. A node's own dial_allow and dtmf_methods replace the top-level
// ones. A scenario is given inline or as the name of a file next to this
// one. The node checks scenarios itself and refuses a bad one by name.
//
// "rooms": [{"room": "family", "name": "Family call", "pin": "482915"}] are
// the conference rooms (rooms.go), the same on every node.
package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"littletad/tad-control/internal/proto"
)

// File is the accounts file.
type File struct {
	DialAllow   []string `json:"dial_allow"`
	DTMFMethods []string `json:"dtmf_methods,omitempty"`
	// Rooms are the conference rooms callers find by PIN; every node has all.
	Rooms []proto.Room `json:"rooms,omitempty"`
	// Nodes gives each node (by id) its accounts. A node that is not
	// listed is connected and configured with none.
	Nodes map[string]NodeFile `json:"nodes"`
}

// NodeFile is what one node gets.
type NodeFile struct {
	DialAllow   []string        `json:"dial_allow,omitempty"`
	DTMFMethods []string        `json:"dtmf_methods,omitempty"`
	Accounts    []proto.Account `json:"accounts"`
	// TokenSHA256 is of the token the page has made for this node, in hex. The
	// token itself is only with the node.
	TokenSHA256 string `json:"token_sha256,omitempty"`
}

// NodeIDs lists the nodes the file names, sorted.
func (f *File) NodeIDs() []string {
	ids := make([]string, 0, len(f.Nodes))
	for id := range f.Nodes {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// TokenSums are the SHA-256 sums of the tokens made on the page, by node id.
func (f *File) TokenSums() map[string]string {
	m := map[string]string{}
	for id, n := range f.Nodes {
		if n.TokenSHA256 != "" {
			m[id] = n.TokenSHA256
		}
	}
	return m
}

// For returns the accounts, dial_allow and dtmf_methods of node id: its own
// if it has any, else the top-level ones.
func (f *File) For(id string) (accounts []proto.Account, dialAllow, dtmf []string) {
	n := f.Nodes[id]
	dialAllow, dtmf = n.DialAllow, n.DTMFMethods
	if dialAllow == nil {
		dialAllow = f.DialAllow
	}
	if dtmf == nil {
		dtmf = f.DTMFMethods
	}
	return n.Accounts, dialAllow, dtmf
}

// Load reads path and puts the scenarios named by file into the accounts.
func Load(path string) (*File, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return parse(path, b)
}

// decode reads the file as it is written: scenarios named by file stay
// names.
func decode(path string, b []byte) (*File, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var f File
	if err := dec.Decode(&f); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &f, nil
}

// parse decodes the file at path from b, checks it and loads the scenarios
// named by file.
func parse(path string, b []byte) (*File, error) {
	f, err := decode(path, b)
	if err != nil {
		return nil, err
	}
	if f.DialAllow == nil {
		f.DialAllow = []string{}
	}
	if err := checkRooms(f.Rooms); err != nil {
		return nil, fmt.Errorf("%s: rooms: %w", path, err)
	}
	for id, n := range f.Nodes {
		if id == "" {
			return nil, fmt.Errorf("%s: nodes: an empty node id", path)
		}
		if n.TokenSHA256 != "" && !reSHA256.MatchString(n.TokenSHA256) {
			return nil, fmt.Errorf("%s: nodes.%s.token_sha256: 64 digits and letters a to f", path, id)
		}
		if err := prepare(path, fmt.Sprintf("nodes.%s.accounts", id), n.Accounts); err != nil {
			return nil, err
		}
	}
	return f, nil
}

// prepare checks a list of accounts and puts the scenarios named by file
// into them.
func prepare(path, where string, accounts []proto.Account) error {
	seen := map[string]bool{}
	for i := range accounts {
		a := &accounts[i]
		if a.Account == "" || a.User == "" || a.Domain == "" {
			return fmt.Errorf("%s: %s[%d]: account, user and domain are required", path, where, i)
		}
		if seen[a.Account] {
			return fmt.Errorf("%s: %s[%d]: duplicate account %q", path, where, i, a.Account)
		}
		seen[a.Account] = true
		if a.PublicNumber != "" && !reE164.MatchString(canon(a.CountryCode, a.PublicNumber)) {
			return fmt.Errorf("%s: %s[%d].public_number: with the country code, as +49 30 1234567", path, where, i)
		}
		if a.PublicNumber != "" && len(a.Lines) > 1 {
			return fmt.Errorf("%s: %s[%d].public_number: not with several lines", path, where, i)
		}
		if err := load(path, fmt.Sprintf("%s[%d].scenario", where, i), &a.Scenario, &a.ScenarioName, &a.ScenarioFile); err != nil {
			return err
		}
		for j := range a.Lines {
			if err := load(path, fmt.Sprintf("%s[%d].lines[%d].scenario", where, i, j), &a.Lines[j].Scenario, &a.Lines[j].ScenarioName, &a.Lines[j].ScenarioFile); err != nil {
				return err
			}
		}
	}
	return nil
}

// load replaces a scenario given as a file name by the file's document,
// and keeps the file's path, and its name without ".json", for the status
// page.
func load(path, where string, sc *json.RawMessage, scName, scFile *string) error {
	var name string
	if json.Unmarshal(*sc, &name) != nil {
		return nil // inline, or none
	}
	*scName = strings.TrimSuffix(filepath.Base(name), ".json")
	if !filepath.IsAbs(name) {
		name = filepath.Join(filepath.Dir(path), name)
	}
	*scFile = name
	b, err := os.ReadFile(name)
	if err != nil {
		return fmt.Errorf("%s: %s: %w", path, where, err)
	}
	if !json.Valid(b) {
		return fmt.Errorf("%s: %s: %s is not JSON", path, where, name)
	}
	var compact bytes.Buffer
	json.Compact(&compact, b)
	*sc = compact.Bytes()
	return nil
}
