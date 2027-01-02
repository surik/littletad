// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

package bot

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"littletad/tad-control/internal/voicemail"
)

const id1, id2 = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"

func TestPass(t *testing.T) {
	dir := t.TempDir()
	box := filepath.Join(dir, "home", "voicemail", "main")
	os.MkdirAll(box, 0o755)
	for _, id := range []string{id1, id2} {
		os.WriteFile(filepath.Join(box, id+".json"), []byte(`{"caller":"017600000001","at":1000,"duration_ms":2000}`), 0o644)
		os.WriteFile(filepath.Join(box, id+".wav"), []byte("RIFF"+id), 0o644)
	}
	store, err := voicemail.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	reply, asked := `{"want":{"messages":true},"services":{"telegram":{"title":"Telegram","on":true,"to":["Anna"]}}}`, []string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		asked = append(asked, r.Method+" "+r.URL.String()+" "+string(b))
		if r.URL.Path == "/sync" {
			io.WriteString(w, reply)
		} else if r.URL.Path != "/audio" {
			http.Error(w, "no such token", http.StatusBadRequest)
		}
	}))
	defer srv.Close()
	c, err := New(srv.URL, Source{Messages: store, Caller: func(m voicemail.Message) string { return m.Caller },
		Mailboxes: func() []string { return []string{"main"} }, Health: func() Health { return Health{Nodes: 1} }})
	if err != nil {
		t.Fatal(err)
	}
	pass := func() news {
		t.Helper()
		asked = nil
		if err := c.pass(t.Context()); err != nil {
			t.Fatal(err)
		}
		var n news
		_, body, _ := strings.Cut(asked[0], "/sync ")
		if err := json.Unmarshal([]byte(body), &n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := pass(); n.Messages != nil || n.Health.Nodes != 1 {
		t.Fatalf("said before it was asked: %+v", n)
	}
	if c.Services()["telegram"].To[0] != "Anna" {
		t.Error(c.Services())
	}
	r1, r2 := `{"node":"home","mailbox":"main","id":"`+id1+`"}`, `{"node":"home","mailbox":"main","id":"`+id2+`"}`
	reply = `{"want":{"messages":true,"heard":[` + r1 + `],"delete":[` + r2 + `],"audio":[` + r1 + `,{"node":"..","mailbox":"main","id":"` + id1 + `"}]}}`
	if n := pass(); len(n.Messages) != 2 || n.Messages[0].From != "017600000001" || n.Messages[0].DurationMS != 2000 {
		t.Fatalf("%+v", n)
	}
	if len(asked) != 2 || asked[1] != "PUT /audio?id="+id1+"&mailbox=main&node=home RIFF"+id1 {
		t.Fatalf("%q", asked)
	}
	reply = `{"want":{"messages":true}}`
	if n := pass(); len(n.Messages) != 1 || !n.Messages[0].Heard || n.Messages[0].ID != id1 {
		t.Fatalf("%+v", n)
	}
	store.Delete("home", "main", id1)
	if n := pass(); n.Messages == nil || len(n.Messages) != 0 { // none, which is not the same as not said
		t.Fatalf("%+v", n)
	}

	w := httptest.NewRecorder()
	c.Settings(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"token":"x"}`)), "telegram/code")
	if w.Code != 400 || !strings.Contains(w.Body.String(), "no such token") || !strings.Contains(asked[len(asked)-1], "POST /settings/telegram/code ") {
		t.Error(w.Code, w.Body, asked)
	}
	for _, path := range []string{"", "../sync", "telegram/../../sync", "telegram//x", "telegram?x", "Telegram%2f"} {
		n, w := len(asked), httptest.NewRecorder()
		c.Settings(w, httptest.NewRequest("POST", "/", nil), path)
		if w.Code != 404 || len(asked) != n {
			t.Errorf("%q: %d", path, w.Code)
		}
	}

	srv.Close()
	c.note(c.pass(t.Context()))
	if c.Problem() != "" {
		t.Error("too early")
	}
	c.answered = time.Now().Add(-time.Hour)
	c.note(c.pass(t.Context()))
	if c.Problem() == "" {
		t.Error("nobody says that it is away")
	}
}

func TestNone(t *testing.T) {
	c, err := New("", Source{})
	if c != nil || err != nil {
		t.Fatal(c, err)
	}
	c.Run(t.Context())
	if c.Services() != nil || c.Problem() != "" {
		t.Error("something of no bot")
	}
	if _, err := New("bot:8091", Source{}); err == nil {
		t.Error("not an address")
	}
}
