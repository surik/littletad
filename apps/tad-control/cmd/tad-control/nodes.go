// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"slices"

	"littletad/tad-control/internal/config"
	"littletad/tad-control/internal/node"
)

// nodeCompose is what starts a node on another machine: deploy/node/compose.yaml,
// which a test compares it with.
//
//go:embed node.compose.yaml
var nodeCompose string

// nodeSetup is the form of "Add node" and "New token": what goes into .env
// besides the token.
type nodeSetup struct {
	Node    string `json:"node"`
	Address string `json:"address"` // of that machine in its network; "": to be filled in there
	Prompts string `json:"prompts"` // language of the voice prompts
}

func (n nodeSetup) check() error {
	if n.Address != "" {
		a, err := netip.ParseAddr(n.Address)
		if err != nil || !a.Is4() || a.IsLoopback() || a.IsUnspecified() {
			return errors.New("the machine's address: as 192.168.1.20")
		}
	}
	if !slices.Contains([]string{"en", "de", "ru"}, n.Prompts) {
		return errors.New("prompts: en, de or ru")
	}
	return nil
}

// env is the file .env next to nodeCompose.
func (n nodeSetup) env(server, token string) string {
	return fmt.Sprintf(`# LittleTAD, node %s.
# Keep this file to yourself:
# the token opens your SIP passwords.
CONTROL_URL=%s
NODE_ID=%s
NODE_TOKEN=%s
# this machine's local address
PUBLIC_ADDR=%s
# the voice prompts: en, de or ru
PROMPT_LANG=%s
`, n.Node, server, n.Node, token, n.Address, n.Prompts)
}

type pageNode struct {
	Accounts int
}

func pageNodes(f *config.File) map[string]*pageNode {
	m := map[string]*pageNode{}
	for id := range f.TokenSums() {
		m[id] = &pageNode{len(f.Nodes[id].Accounts)}
	}
	return m
}

// nodesURL checks where nodes on other machines connect ("": they cannot).
// They get passwords there, so only with TLS.
func nodesURL(s string) error {
	u, err := url.Parse(s)
	if s != "" && (err != nil || u.Scheme != "wss" || u.Host == "" || u.Path != "/v1/node" || u.User != nil || u.RawQuery != "") {
		return fmt.Errorf("%q: wss://HOST/v1/node", s)
	}
	return nil
}

var errNoNodes = errors.New("nodes on other machines cannot connect here: that needs WEB_DOMAIN and WEB_NODES=1")

func newToken() (token, sum string) {
	b := make([]byte, 32)
	rand.Read(b) // never fails
	token = hex.EncodeToString(b)
	return token, node.TokenSum(token)
}

// setUpNode adds a node (again false), or gives one a new token. The answer is
// the only time the token is seen: here stays its sum.
func setUpNode(reg *node.Registry, store *config.Store, server string, byEnv map[string]string, again bool, may func() error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !mayPost(w, r) {
			return
		}
		err := may()
		if err == nil && server == "" {
			err = errNoNodes
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		var n nodeSetup
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxEdit))
		dec.DisallowUnknownFields()
		if err = dec.Decode(&n); err == nil {
			err = n.check()
		}
		if _, ok := byEnv[n.Node]; ok && err == nil {
			err = errors.New("the token of this node is set by the deployment (TAD_CONTROL_TOKENS)")
		}
		if !again && err == nil && reg.Node(n.Node) != nil {
			err = errors.New("a node of this name is connected already")
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		token, sum := newToken()
		done := "node added"
		if again {
			done = "new token"
			_, err = store.SetNodeToken(n.Node, sum)
		} else {
			_, err = store.AddNode(n.Node, sum)
		}
		if err != nil {
			nodeError(w, err)
			return
		}
		reg.Disconnect(n.Node) // who is there with the old one
		slog.Info(done, "node", n.Node)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		json.NewEncoder(w).Encode(struct {
			Node    string `json:"node"`
			Compose string `json:"compose"`
			Env     string `json:"env"`
		}{n.Node, nodeCompose, n.env(server, token)})
	}
}

func deleteNode(reg *node.Registry, store *config.Store, may func() error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !mayPost(w, r) {
			return
		}
		if err := may(); err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		id := r.URL.Query().Get("node")
		if _, err := store.DeleteNode(id); err != nil {
			nodeError(w, err)
			return
		}
		reg.Disconnect(id)
		slog.Info("node deleted", "node", id)
		w.Write([]byte("deleted\n"))
	}
}

func nodeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, os.ErrNotExist):
		http.Error(w, "no such node", http.StatusNotFound)
	case errors.Is(err, config.ErrReadOnly):
		http.Error(w, err.Error(), http.StatusConflict)
	default:
		http.Error(w, err.Error(), http.StatusBadRequest)
	}
}
