// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"littletad/tad-control/internal/bot"
	"littletad/tad-control/internal/node"
)

const errBotNoPassword = "the page has no password (WEB_PASSWORD), so the bot cannot be set up on it"

// botSettings hands the page's requests about the bot on to it: it has its
// settings itself. Without a password the page has none of them: a code that
// adds a chat opens all messages.
func botSettings(c *bot.Client, password bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if c == nil {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodGet && !mayPost(w, r) {
			return
		}
		if !password {
			http.Error(w, errBotNoPassword, http.StatusConflict)
			return
		}
		if r.Method == http.MethodPost {
			slog.Info("api", "path", r.URL.Path)
		}
		c.Settings(w, r, r.PathValue("path"))
	}
}

// health is the top of the page, for a chat.
func health(s node.Snapshot) bot.Health {
	h := bot.Health{Problems: []string{}, Nodes: len(s.Nodes), Online: s.Online, Accounts: s.SIPAccounts, Registered: s.Registered, Calls: s.Calls}
	for _, p := range s.Problems {
		switch p.Kind {
		case "registration":
			text := "account " + p.Account + " is not registered"
			if len(p.Numbers) > 0 {
				text += ", " + strings.Join(p.Numbers, ", ") + " cannot be reached"
			}
			h.Problems = append(h.Problems, text)
		case "offline":
			h.Problems = append(h.Problems, "node "+p.Node+" is not connected")
		case "draining":
			h.Problems = append(h.Problems, "node "+p.Node+" takes no new calls")
		case "sounds":
			h.Problems = append(h.Problems, fmt.Sprintf("node %s misses %d sound(s)", p.Node, len(p.Files)))
		}
	}
	return h
}
