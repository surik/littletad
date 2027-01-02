// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/gorilla/websocket"

	"littletad/tad-control/internal/config"
	"littletad/tad-control/internal/node"
	"littletad/tad-control/internal/proto"
)

func TestNodeCompose(t *testing.T) {
	b, err := os.ReadFile("../../../../deploy/node/compose.yaml")
	if errors.Is(err, os.ErrNotExist) {
		t.Skip("not in the repository")
	}
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != nodeCompose {
		t.Error("node.compose.yaml here is not deploy/node/compose.yaml: copy it")
	}
}

func TestNodesURL(t *testing.T) {
	for s, ok := range map[string]bool{
		"": true, "wss://pbx.example.org/v1/node": true, "wss://pbx.example.org:8443/v1/node": true,
		"ws://pbx.example.org/v1/node": false, "wss:///v1/node": false, "wss://pbx.example.org": false,
		"https://pbx.example.org/v1/node": false, "wss://u:p@pbx.example.org/v1/node": false,
	} {
		if err := nodesURL(s); (err == nil) != ok {
			t.Errorf("%q: %v", s, err)
		}
	}
}

func TestNodes(t *testing.T) {
	file := filepath.Join(t.TempDir(), "accounts.json")
	if _, err := config.Create(file, "here"); err != nil {
		t.Fatal(err)
	}
	store, err := config.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"fixed": "secret"}
	reg := node.NewRegistry(node.Config{
		TokenSums: func() map[string]string { return store.File().TokenSums() },
		Nodes:     func() []string { return store.File().NodeIDs() },
	})
	srv := httptest.NewServer(reg)
	defer srv.Close()
	var no error
	may := func() error { return no }
	const at = "wss://pbx.example.org/v1/node"
	add, again := setUpNode(reg, store, at, env, false, may), setUpNode(reg, store, at, env, true, may)
	del := deleteNode(reg, store, may)
	do := func(h http.HandlerFunc, method, query, body string, hdr ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://ctl.test/x?"+query, strings.NewReader(body))
		for i := 0; i+1 < len(hdr); i += 2 {
			r.Header.Set(hdr[i], hdr[i+1])
		}
		w := httptest.NewRecorder()
		h(w, r)
		return w
	}
	form := func(name string) string { return `{"node":"` + name + `","address":"192.168.1.20","prompts":"de"}` }
	token := func(w *httptest.ResponseRecorder) string {
		t.Helper()
		var d struct{ Node, Compose, Env string }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &d) != nil {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		for _, line := range []string{"CONTROL_URL=" + at, "NODE_ID=" + d.Node, "PUBLIC_ADDR=192.168.1.20", "PROMPT_LANG=de"} {
			if !strings.Contains(d.Env, "\n"+line+"\n") {
				t.Errorf("no %s in\n%s", line, d.Env)
			}
		}
		m := regexp.MustCompile(`(?m)^NODE_TOKEN=([0-9a-f]{64})$`).FindStringSubmatch(d.Env)
		if m == nil || d.Compose != nodeCompose {
			t.Fatalf("answer: %s", w.Body)
		}
		if b, _ := os.ReadFile(file); strings.Contains(string(b), m[1]) {
			t.Error("the token itself is in the accounts file")
		}
		return m[1]
	}
	// connect as node id, through the proxy; the connection, or nil if refused
	connect := func(id, token string) *websocket.Conn {
		t.Helper()
		d := websocket.Dialer{Subprotocols: []string{proto.Subprotocol}}
		c, _, err := d.Dial("ws"+strings.TrimPrefix(srv.URL, "http"),
			http.Header{"Authorization": {"Bearer " + token}, "X-Forwarded-For": {"192.0.2.7"}})
		if err != nil {
			return nil
		}
		t.Cleanup(func() { c.Close() })
		b, _ := json.Marshal(proto.Hello{Proto: proto.Version, NodeID: id, Token: token})
		c.WriteJSON(proto.Envelope{Kind: proto.KindHello, Data: b})
		var e proto.Envelope
		if c.ReadJSON(&e) != nil || e.Kind != proto.KindWelcome {
			return nil
		}
		return c
	}

	for _, c := range []struct {
		name string
		got  *httptest.ResponseRecorder
		want int
	}{
		{"GET", do(add, "GET", "", ""), 405},
		{"another site", do(add, "POST", "", form("home"), "Origin", "http://evil.test"), 403},
		{"no name", do(add, "POST", "", form("")), 400},
		{"a path", do(add, "POST", "", form("..")), 400},
		{"a space", do(add, "POST", "", form("a b")), 400},
		{"a line break", do(add, "POST", "", form(`a\nX=1`)), 400},
		{"there already", do(add, "POST", "", form("here")), 400},
		{"there already, but for the case", do(add, "POST", "", form("Here")), 400},
		{"of the deployment", do(add, "POST", "", form("fixed")), 400},
		{"address", do(add, "POST", "", `{"node":"home","address":"x\nY=1","prompts":"de"}`), 400},
		{"prompts", do(add, "POST", "", `{"node":"home","prompts":"$(id)"}`), 400},
		{"new token, not of the page", do(again, "POST", "", form("here")), 400},
		{"new token, unknown", do(again, "POST", "", form("home")), 404},
		{"delete, not of the page", do(del, "POST", "node=here", ""), 400},
		{"delete, unknown", do(del, "POST", "node=home", ""), 404},
		{"no address for nodes", do(setUpNode(reg, store, "", env, false, may), "POST", "", form("home")), 409},
	} {
		if c.got.Code != c.want {
			t.Errorf("%s: %d %s, want %d", c.name, c.got.Code, c.got.Body, c.want)
		}
	}
	no = errors.New("no")
	for _, h := range []http.HandlerFunc{add, again, del} {
		if w := do(h, "POST", "node=home", form("home")); w.Code != 409 {
			t.Errorf("read-only: %d", w.Code)
		}
	}
	no = nil
	if n := len(store.File().Nodes); n != 1 {
		t.Fatalf("%d nodes after refusals", n)
	}

	first := token(do(add, "POST", "", form("home")))
	if connect("home", "nope") != nil {
		t.Error("connected with a wrong token")
	}
	// "here" needs no token on the stack's network; the internet is not that
	if connect("here", first) != nil {
		t.Error("connected as another node")
	}
	c := connect("home", first)
	if c == nil {
		t.Fatal("not connected")
	}
	if s := (status{Snapshot: reg.Snapshot(), NodesElsewhere: true, PageNodes: pageNodes(store.File())}); true {
		var page strings.Builder
		if err := statusPage.ExecuteTemplate(&page, "content", s); err != nil {
			t.Fatal(err)
		}
		p := page.String()
		for _, want := range []string{`data-node-setup="home"`, `node/delete?node=home"`, `data-node-setup=""`} {
			if !strings.Contains(p, want) {
				t.Errorf("no %s on the page", want)
			}
		}
		for _, not := range []string{`data-node-setup="here"`, `node/delete?node=here"`, "WEB_NODES=1"} {
			if strings.Contains(p, not) {
				t.Errorf("%s on the page", not)
			}
		}
		if b, _ := json.Marshal(s); strings.Contains(string(b), node.TokenSum(first)) {
			t.Error("the sum is in /api/status")
		}
	}

	second := token(do(again, "POST", "", form("home")))
	for {
		var e proto.Envelope
		if err := c.ReadJSON(&e); err != nil {
			if !websocket.IsCloseError(err, proto.CloseBadAuth) {
				t.Errorf("closed with %v", err)
			}
			break
		}
	}
	if first == second || connect("home", first) != nil || connect("home", second) == nil {
		t.Error("the new token is not the one that counts")
	}

	// its Config on the page neither shows the sum nor loses it
	b, _, err := store.Node("home")
	if err != nil || strings.Contains(string(b), "token") {
		t.Errorf("config: %s %v", b, err)
	}
	if _, err := store.SetNode("home", []byte(`{"accounts": [{"account": "a", "user": "a", "domain": "x.test"}]}`)); err != nil {
		t.Fatal(err)
	}
	if connect("home", second) == nil {
		t.Error("the token is lost with a change of the accounts")
	}
	if w := do(del, "POST", "node=home", ""); w.Code != 400 || !strings.Contains(w.Body.String(), "accounts") {
		t.Errorf("delete with accounts: %d %s", w.Code, w.Body)
	}
	if _, err := store.SetNode("home", []byte(`{"accounts": []}`)); err != nil {
		t.Fatal(err)
	}
	if w := do(del, "POST", "node=home", ""); w.Code != 200 {
		t.Errorf("delete: %d %s", w.Code, w.Body)
	}
	if connect("home", second) != nil || store.File().Nodes["home"].TokenSHA256 != "" {
		t.Error("deleted, and still let in")
	}
}
