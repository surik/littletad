// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

package config

import (
	"encoding/json"
	"slices"
	"strings"
)

// Sounds lists the sound files the scenarios play (docs/scenario.md), each
// with the blocks that do, as "scenario: block". A name with a variable in it
// is known only during a call and left out. more are scenarios that no account
// need have.
func (f *File) Sounds(more []ScenarioFile) map[string][]string {
	out := map[string][]string{}
	add := func(scenario, account string, raw json.RawMessage) {
		if scenario == "" {
			scenario = "account " + account // written into the accounts file
		}
		var sc struct {
			Blocks map[string]map[string]any `json:"blocks"`
		}
		if json.Unmarshal(raw, &sc) != nil {
			return
		}
		for id, b := range sc.Blocks {
			use := scenario + ": " + id
			if name, _ := b["name"].(string); name != "" {
				use = scenario + ": " + name
			}
			played(b, func(file string) {
				if !slices.Contains(out[file], use) {
					out[file] = append(out[file], use)
				}
			})
		}
	}
	for _, n := range f.Nodes {
		for _, a := range n.Accounts {
			add(a.ScenarioName, a.Account, a.Scenario)
			for _, l := range a.Lines {
				add(l.ScenarioName, a.Account, l.Scenario)
			}
		}
	}
	for _, sc := range more {
		add(strings.TrimSuffix(sc.Base, ".json"), "", sc.Doc)
	}
	for _, uses := range out {
		slices.Sort(uses)
	}
	return out
}

// Mailboxes are those the accounts' scenarios put messages into.
func (f *File) Mailboxes() []string {
	out := []string{}
	add := func(raw json.RawMessage) {
		var sc struct {
			Blocks map[string]struct {
				Type    string `json:"type"`
				Mailbox string `json:"mailbox"`
			} `json:"blocks"`
		}
		json.Unmarshal(raw, &sc)
		for _, b := range sc.Blocks {
			if b.Mailbox == "" {
				b.Mailbox = "main"
			}
			if b.Type == "record" && !slices.Contains(out, b.Mailbox) {
				out = append(out, b.Mailbox)
			}
		}
	}
	for _, n := range f.Nodes {
		for _, a := range n.Accounts {
			add(a.Scenario)
			for _, l := range a.Lines {
				add(l.Scenario)
			}
		}
	}
	slices.Sort(out)
	return out
}

// played calls f with every file name in a block, at any depth.
func played(v any, f func(string)) {
	switch v := v.(type) {
	case map[string]any:
		for k, x := range v {
			if k == "files" || k == "announce" || k == "play_to_callee" {
				names, _ := x.([]any)
				for _, n := range names {
					if s, ok := n.(string); ok && s != "" && !strings.Contains(s, "${") {
						f(s)
					}
				}
				continue
			}
			played(x, f)
		}
	case []any:
		for _, x := range v {
			played(x, f)
		}
	}
}
