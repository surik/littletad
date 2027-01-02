// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"littletad/tad-control/internal/config"
	"littletad/tad-control/internal/mail"
	"littletad/tad-control/internal/node"
	"littletad/tad-control/internal/proto"
	"littletad/tad-control/internal/sounds"
	"littletad/tad-control/internal/speech"
	"littletad/tad-control/internal/voicemail"
)

// The status page renders the summary, problems, SIP account cards with
// their numbers and scenarios, local accounts, nodes and ended calls.
func TestStatusPage(t *testing.T) {
	cpu := 0.5
	now := time.Now()
	menu := []node.FlowStep{{Name: "Main menu"}, {Key: "1", Name: "Information"}, {Key: "3", Name: "PIN"}}
	snap := node.Snapshot{
		Nodes: []node.Status{
			{ID: "n1", Version: "0.10.0", MaxCalls: 4, Connected: now,
				Load: &proto.Heartbeat{Calls: 2, Rooms: 1, CPU: &cpu}, Draining: true},
			{ID: "n2", Offline: true},
		},
		Online: 1, Registered: 1, SIPAccounts: 2, Local: []string{"conf"},
		Accounts: []node.AccountView{
			{ID: "acc-2", Node: "n1", Registrar: "sip.example.com", State: "failed", Code: 403, Since: now,
				Lines: []node.LineView{{Line: "main", Numbers: []string{"+4930999"}, Driver: "node", Scenario: "support"}}},
			{ID: "acc-1", Node: "n1", Registrar: "sip.example.com", State: "registered", Code: 200, ExpiresS: 600, Since: now,
				Lines: []node.LineView{
					{Line: "main", Numbers: []string{"+4930123"}, Driver: "node", Scenario: "menu", Steps: menu, Calls: 2},
					{Line: "ext", Prefixes: []string{"+4930124"}, Driver: "node"},
					{Line: "rest", Any: true, Driver: "control_plane"},
				}},
			{ID: "conf", Node: "n1", Local: true,
				Lines: []node.LineView{{Own: "conf", Driver: "node", Scenario: "conf"}}},
		},
		Problems: []node.Problem{
			{Kind: "offline", Node: "n2"},
			{Kind: "draining", Node: "n1"},
			{Kind: "registration", Node: "n1", Account: "acc-2", Code: 403, Since: now, Numbers: []string{"+4930999"}},
		},
		Recent: []node.EndedCall{{ID: "abcdef123456", Node: "n1", Account: "acc-1",
			Line: "main", LastRoom: "room-7", Ended: now, Reason: "remote_hangup", Code: 200, NoMessage: "silence"}},
	}
	var b strings.Builder
	if err := statusPage.ExecuteTemplate(&b, "page", status{Snapshot: snap}); err != nil {
		t.Fatal(err)
	}
	page := b.String()
	for _, want := range []string{
		`class="bad">Nodes <b title="connected">1/2</b>`, `class="bad">Accounts <b title="registered">1/2</b>`,
		"Node <b>n2</b> is not connected", "Node <b>n1</b> is draining",
		"no message: only silence was heard",
		"SIP account <b>acc-2</b> on node <b>n1</b>: registration failed, 403", "&#43;4930999 do not ring here",
		`class="acc bad"`, `class="tag ok">registered`, "renews every 600 s", "sip.example.com · node n1",
		"&#43;4930123", "menu", "<span>Main menu</span><i>1</i><span>Information</span>", "2 calls",
		"&#43;4930124…", "the rest is the extension", "any other number", "control plane decides", `href="https://github.com/surik/littletad"`,
		`<details id="local">`, "reached only from inside: conf<", "own number",
		"draining", "50%", "not connected", "room-7", "caller hung up",
		fmt.Sprintf(`<time data-ms="%d">`, now.UnixMilli()), // the browser makes it local
	} {
		if !strings.Contains(page, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	// a failed account comes first, before the registered one
	if strings.Index(page, ">acc-2<") > strings.Index(page, ">acc-1<") {
		t.Error("the failed account is not first")
	}
	// a draining node gets no Drain button
	if strings.Contains(page, "/api/drain?node=n1") {
		t.Error("a draining node has a Drain button")
	}
}

// Rooms get their controls; values in the button URLs are escaped.
func TestStatusPageControls(t *testing.T) {
	now := time.Now()
	member := node.CallStatus{ID: "C1", Node: "n1", From: "sip:a@x", Room: "r 1&2", Joined: now,
		State: "in room", Muted: true, Role: "listener", Started: now}
	snap := node.Snapshot{
		Nodes: []node.Status{{ID: "n1", Connected: now, MaxCalls: 4, Calls: []node.CallStatus{member}}},
		Live:  []node.CallStatus{member},
		Rooms: []node.Room{{Name: "r 1&2", Node: "n1", Members: []node.CallStatus{member}, Since: now,
			Through: []string{"trunk", `b"c`}, Calling: []node.CallStatus{{ID: "C2", From: "+4930", Account: "trunk",
				State: "calling", Outgoing: true, Started: now}}}},
		Calls: 1,
	}
	var b strings.Builder
	if err := statusPage.ExecuteTemplate(&b, "content", status{Snapshot: snap}); err != nil {
		t.Fatal(err)
	}
	part := b.String()
	for _, want := range []string{
		`/api/room/end?node=n1&amp;room=r&#43;1%262`,
		`/api/room/invite?node=n1&amp;room=r&#43;1%262`, `data-through="[&#34;trunk&#34;,&#34;b\&#34;c&#34;]"`,
		`/api/call/hangup?node=n1&amp;call=C2`, ">calling<",
		`/api/call/mute?node=n1&amp;call=C1&amp;muted=false`, ">Unmute<",
		`/api/call/hangup?node=n1&amp;call=C1`, "listener", `/api/drain?node=n1`, "width:25%", `class="tag bad">muted`,
	} {
		if !strings.Contains(part, want) {
			t.Errorf("part lacks %q", want)
		}
	}
	// the call is on the room's card, not in the table of calls as well
	if n := strings.Count(part, "/api/call/hangup?node=n1&amp;call=C1"); n != 1 {
		t.Errorf("the call in the room is listed %d times", n)
	}
	if strings.Contains(part, "<script") {
		t.Error("the part repeats the page's script")
	}
}

// Every tab leads to a section of the page, and the page's style and script
// know it.
func TestStatusPageSections(t *testing.T) {
	var b strings.Builder
	if err := statusPage.ExecuteTemplate(&b, "page", status{Voicemail: true, SoundFiles: true}); err != nil {
		t.Fatal(err)
	}
	links := regexp.MustCompile(`href="#(\w+)"`).FindAllStringSubmatch(b.String(), -1)
	if len(links) < 5 {
		t.Errorf("links: %v", links)
	}
	for _, l := range links {
		if !strings.Contains(b.String(), `<section id="`+l[1]+`">`) {
			t.Errorf("no section %q", l[1])
		}
		if !strings.Contains(b.String(), "html[data-tab="+l[1]+"]") {
			t.Errorf("tab %q shows nothing", l[1])
		}
	}
}

// The icon is the project's mark, unchanged, and a PNG for the rest.
func TestIcon(t *testing.T) {
	mark, err := os.ReadFile("../../../../docs/brand/mark.svg")
	if errors.Is(err, os.ErrNotExist) {
		t.Log("docs/brand is not here, the mark is not compared") // only apps/tad-control was copied
	} else if string(mark) != markSVG {
		t.Error("favicon.svg is not docs/brand/mark.svg")
	}
	if got := http.DetectContentType(markPNG); got != "image/png" {
		t.Errorf("favicon.png is %s", got)
	}
	w := httptest.NewRecorder()
	icon("image/svg+xml", []byte(markSVG))(w, httptest.NewRequest("GET", "/favicon.svg", nil))
	if w.Header().Get("Content-Type") != "image/svg+xml" || w.Body.String() != markSVG {
		t.Errorf("icon: %v", w.Header())
	}
}

// The action endpoints: POST only, same origin only, known node.
func TestActionGuards(t *testing.T) {
	reg := node.NewRegistry(node.Config{})
	h := action(reg, func(*node.Node, *http.Request) (string, error) { return "done", nil })
	for _, tc := range []struct {
		name, method string
		hdr          map[string]string
		code         int
	}{
		{"get", "GET", nil, http.StatusMethodNotAllowed},
		{"other site", "POST", map[string]string{"Origin": "https://evil.example"}, http.StatusForbidden},
		{"fetch metadata", "POST", map[string]string{"Sec-Fetch-Site": "cross-site"}, http.StatusForbidden},
		{"same origin, no node", "POST", map[string]string{"Origin": "http://ctl.test", "Sec-Fetch-Site": "same-origin"}, http.StatusNotFound},
		{"curl, no node", "POST", nil, http.StatusNotFound},
	} {
		r := httptest.NewRequest(tc.method, "http://ctl.test/api/call/hangup?node=n1&call=C1", nil)
		for k, v := range tc.hdr {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		h(w, r)
		if w.Code != tc.code {
			t.Errorf("%s: %d, want %d", tc.name, w.Code, tc.code)
		}
	}
}

// The editor endpoints: GET the file, POST it back checked, nothing for
// files the accounts file does not name, no POST from another site.
func TestEditor(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "menu.json"), []byte(`{"start":"a","blocks":{"a":{"type":"hangup"}}}`), 0o644)
	p := filepath.Join(dir, "accounts.json")
	os.WriteFile(p, []byte(`{"nodes":{"n":{"accounts":[{"account":"a","user":"u","domain":"d","scenario":"menu.json"}]}}}`), 0o600)
	store, err := config.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	reg := node.NewRegistry(node.Config{})
	h := editor(reg, nil,
		func(r *http.Request) ([]byte, error, error) { return store.Scenario(r.URL.Query().Get("file")) },
		func(r *http.Request, b []byte) (*config.Change, string, error) {
			c, err := store.SetScenario(r.URL.Query().Get("file"), b)
			return c, "", err
		})
	do := func(method, file, body string, hdr ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://ctl.test/api/scenario?file="+url.QueryEscape(file), strings.NewReader(body))
		for i := 0; i+1 < len(hdr); i += 2 {
			r.Header.Set(hdr[i], hdr[i+1])
		}
		w := httptest.NewRecorder()
		h(w, r)
		return w
	}
	menu := filepath.Join(dir, "menu.json")
	if w := do("GET", menu, ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"start":"a"`) || w.Header().Get("X-Read-Only") != "" {
		t.Errorf("get: %d %q", w.Code, w.Body)
	}
	if w := do("GET", p, ""); w.Code != 404 {
		t.Errorf("the accounts file as a scenario: %d", w.Code)
	}
	if w := do("POST", menu, `{"start":"x","blocks":{"a":{"type":"hangup"}}}`); w.Code != 400 || !strings.Contains(w.Body.String(), "no such block") {
		t.Errorf("bad scenario: %d %q", w.Code, w.Body)
	}
	if w := do("POST", menu, `{"start":"b","blocks":{"b":{"type":"hangup"}}}`, "Origin", "https://evil.example"); w.Code != 403 {
		t.Errorf("cross-site: %d", w.Code)
	}
	if w := do("POST", menu, `{"start":"b","blocks":{"b":{"type":"hangup"}}}`); w.Code != 200 || !strings.Contains(w.Body.String(), "saved; no node connected") {
		t.Errorf("save: %d %q", w.Code, w.Body)
	}
	if b, _ := os.ReadFile(menu); !strings.Contains(string(b), `"start":"b"`) {
		t.Errorf("not saved: %s", b)
	}
}

// Messages: listed on the page and in /api/status, played with ranges,
// marked as heard, deleted.
func TestMessages(t *testing.T) {
	const id = "01a2942c-0000-7000-8000-000000000001"
	dir := t.TempDir()
	box := filepath.Join(dir, "n1", "voicemail", "home")
	if err := os.MkdirAll(box, 0o755); err != nil {
		t.Fatal(err)
	}
	for ext, text := range map[string]string{".wav": "RIFF0123456789",
		".json": `{"caller":"<b>+4930123","called":"+4930999","account":"acc","line":"main","at":1766325600000,"duration_ms":65000}`} {
		if err := os.WriteFile(filepath.Join(box, id+ext), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	store, err := voicemail.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	reg := node.NewRegistry(node.Config{})
	render := func(s status) string {
		var b strings.Builder
		if err := statusPage.ExecuteTemplate(&b, "content", s); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	query := "node=n1&mailbox=home&id=" + id
	html := "node=n1&amp;mailbox=home&amp;id=" + id
	page := render(newStatus(reg, store))
	for _, want := range []string{`class="new">Messages <b>1 new</b>`, "&lt;b&gt;&#43;4930123", "&#43;4930999", "1:05",
		`data-ms="1766325600000"`, `data-play="/api/message/audio?` + html, `data-heard="/api/message/heard?` + html,
		`href="/api/messages/export"`, `data-api="/api/message/delete?` + html, `<tr class="new">`} {
		if !strings.Contains(page, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if p := render(newStatus(reg, nil)); strings.Contains(p, "essages") {
		t.Error("messages on the page without -recordings")
	}
	b, _ := json.Marshal(newStatus(reg, store))
	if !strings.Contains(string(b), `"NewMessages":1`) || !strings.Contains(string(b), `"Nodes":`) {
		t.Errorf("status %s", b)
	}

	do := func(h http.HandlerFunc, method, query string, hdr ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://ctl.test/x?"+query, nil)
		for i := 0; i+1 < len(hdr); i += 2 {
			r.Header.Set(hdr[i], hdr[i+1])
		}
		w := httptest.NewRecorder()
		h(w, r)
		return w
	}
	w := do(audio(store), "GET", query, "Range", "bytes=4-6")
	if w.Code != http.StatusPartialContent || w.Body.String() != "012" || w.Header().Get("Content-Type") != "audio/wav" {
		t.Errorf("audio: %d %q %v", w.Code, w.Body, w.Header())
	}
	if w := do(audio(store), "GET", "node=..&mailbox=home&id="+id); w.Code != http.StatusNotFound {
		t.Errorf("a path: %d", w.Code)
	}
	w = do(export(store, "messages"), "GET", "")
	if b := w.Body.Bytes(); w.Code != http.StatusOK || !bytes.HasPrefix(b, []byte("PK")) || !bytes.Contains(b, []byte("RIFF0123456789")) ||
		w.Header().Get("Content-Type") != "application/zip" || !strings.Contains(w.Header().Get("Content-Disposition"), ".zip") {
		t.Errorf("export: %d %v", w.Code, w.Header())
	}
	if w := do(export(store, "messages"), "GET", "since=yesterday"); w.Code != http.StatusBadRequest {
		t.Errorf("export since yesterday: %d", w.Code)
	}
	if w := do(export(nil, "messages"), "GET", ""); w.Code != http.StatusNotFound {
		t.Errorf("export without -recordings: %d", w.Code)
	}
	if s := newStatus(reg, store); s.NewMessages != 1 {
		t.Error("an export marks messages as heard")
	}
	del, heard := message(store.Delete, "deleted"), message(store.SetHeard, "heard")
	if w := do(del, "GET", query); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET delete: %d", w.Code)
	}
	if w := do(del, "POST", query, "Origin", "https://evil.example"); w.Code != http.StatusForbidden {
		t.Errorf("delete from another site: %d", w.Code)
	}
	if w := do(heard, "POST", query); w.Code != http.StatusOK {
		t.Errorf("heard: %d", w.Code)
	}
	if s := newStatus(reg, store); s.NewMessages != 0 || len(s.Messages) != 1 {
		t.Errorf("after heard: %+v", s.Messages)
	} else if strings.Contains(render(s), "data-heard") {
		t.Error("a heard message is marked again")
	}
	if w := do(del, "POST", query); w.Code != http.StatusOK {
		t.Errorf("delete: %d", w.Code)
	}
	if w := do(del, "POST", query); w.Code != http.StatusNotFound {
		t.Errorf("delete again: %d", w.Code)
	}
}

// An export that cannot be finished is no file that looks complete.
func TestExportBreaksOff(t *testing.T) {
	const id = "01a2942c-0000-7000-8000-000000000001"
	dir := t.TempDir()
	box := filepath.Join(dir, "n1", "voicemail", "home")
	// a directory opens, but cannot be read
	if err := os.MkdirAll(filepath.Join(box, id+".wav"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(box, id+".json"), []byte(`{"at":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	store, err := voicemail.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(export(store, "messages"))
	defer srv.Close()
	r, err := http.Get(srv.URL)
	if err == nil {
		_, err = io.ReadAll(r.Body)
		r.Body.Close()
	}
	if err == nil {
		t.Error("the client did not notice")
	}
}

func TestParseDays(t *testing.T) {
	for s, want := range map[string]int{"0": 0, "30": 30, "36500": 36500} {
		if n, err := parseDays(s); err != nil || n != want {
			t.Errorf("%s: %d, %v", s, n, err)
		}
	}
	for _, s := range []string{"", "-1", "30d", "1.5", "36501", "99999999999999999999"} {
		if _, err := parseDays(s); err == nil {
			t.Errorf("%q taken", s)
		}
	}
}

// The page says how long messages are kept, and which go soon.
func TestMessagesDays(t *testing.T) {
	left := func(d time.Duration) voicemail.Message {
		return voicemail.Message{Node: "n", Mailbox: "m", ID: "i", At: time.Now().AddDate(0, 0, -30).Add(d + time.Minute).UnixMilli()}
	}
	const day = 24 * time.Hour
	for _, tc := range []struct {
		m    voicemail.Message
		days int
		want string
	}{
		{left(8 * day), 30, ""},
		{left(6 * day), 30, "deleted in 6 days"},
		{left(day), 30, "deleted in 1 day"},
		{left(time.Hour), 30, "deleted within a day"},
		{left(-time.Hour), 30, "deleted within a day"}, // the next pass takes it
		{left(time.Hour), 0, ""},
		{voicemail.Message{}, 30, ""},
	} {
		if got := leaves(tc.m, tc.days); got != tc.want {
			t.Errorf("%v, %d days: %q, want %q", tc.m.Time(), tc.days, got, tc.want)
		}
	}
	for days, want := range map[int]bool{30: true, 0: false} {
		var b strings.Builder
		if err := statusPage.ExecuteTemplate(&b, "content", status{Voicemail: true, MessagesDays: days,
			Messages: []voicemail.Message{left(2 * day)}}); err != nil {
			t.Fatal(err)
		}
		for _, text := range []string{"deleted after 30 days", "deleted in 2 days"} {
			if strings.Contains(b.String(), text) != want {
				t.Errorf("%d days: %q on the page: %v", days, text, !want)
			}
		}
	}
}

// Sounds: listed with who plays them, put there, played, deleted; view only
// where they cannot be written.
func TestSounds(t *testing.T) {
	dir := t.TempDir()
	store, err := sounds.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	do := func(h http.HandlerFunc, method, name, body string, hdr ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://ctl.test/api/sound?name="+url.QueryEscape(name), strings.NewReader(body))
		for i := 0; i+1 < len(hdr); i += 2 {
			r.Header.Set(hdr[i], hdr[i+1])
		}
		w := httptest.NewRecorder()
		h(w, r)
		return w
	}
	wav := "RIFF\xa4\x1f\x00\x00WAVEfmt \x10\x00\x00\x00\x01\x00\x01\x00\x40\x1f\x00\x00\x80\x3e\x00\x00\x02\x00\x10\x00data\x80\x1f\x00\x00" + strings.Repeat("ab", 4032)
	const name = "greeting.wav"
	for _, c := range []struct {
		what, method, name, body string
		hdr                      []string
		code                     int
	}{
		{"none yet", "GET", name, "", nil, 404},
		{"other site", "POST", name, wav, []string{"Origin", "https://evil.example"}, 403},
		{"method", "PUT", name, wav, nil, 405},
		{"no WAV", "POST", name, "hello", nil, 400},
		{"name", "POST", "../x.wav", wav, nil, 400},
		{"too big", "POST", name, strings.Repeat("x", int(sounds.MaxBytes)+1), nil, 413},
		{"saved", "POST", name, wav, nil, 200},
		{"there", "GET", name, "", nil, 200},
		{"a part", "GET", name, "", []string{"Range", "bytes=0-3"}, 206},
	} {
		if w := do(sound(store), c.method, c.name, c.body, c.hdr...); w.Code != c.code {
			t.Errorf("%s: %d %q", c.what, w.Code, w.Body)
		}
	}
	page := func() string {
		s := status{SoundFiles: true, Sounds: store.List(map[string][]string{name: {"voicemail: Greeting"}, "thanks.wav": {"voicemail: thanks"}})}
		if err := store.ReadOnly(); err != nil {
			s.SoundsReadOnly = strings.TrimPrefix(err.Error(), "read-only: ")
		}
		var b strings.Builder
		if err := statusPage.ExecuteTemplate(&b, "content", s); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	has := func(p string, want ...string) {
		t.Helper()
		for _, s := range want {
			if !strings.Contains(p, s) {
				t.Errorf("page lacks %q", s)
			}
		}
	}
	has(page(), `data-play="/api/sound?name=greeting.wav"`, "voicemail: Greeting", "Replace…", "Use your own…", "New sound…", "/api/sound/delete?name=greeting.wav")
	if os.Getuid() != 0 {
		os.Chmod(dir, 0o555)
		p := page()
		has(p, "view only: cannot write in", `data-play="/api/sound?name=greeting.wav"`)
		if strings.Contains(p, "data-sound=") || strings.Contains(p, "/api/sound/delete") {
			t.Error("a page for viewing has buttons to change")
		}
		if w := do(sound(store), "POST", name, wav); w.Code != 409 {
			t.Errorf("read-only: %d", w.Code)
		}
		os.Chmod(dir, 0o755)
	}
	if w := do(deleteSound(store), "POST", name, ""); w.Code != 200 {
		t.Errorf("delete: %d", w.Code)
	}
	if w := do(deleteSound(store), "POST", name, ""); w.Code != 404 {
		t.Errorf("deleted twice: %d", w.Code)
	}
	if w := do(sound(nil), "GET", name, ""); w.Code != 404 {
		t.Errorf("no directory: %d", w.Code)
	}
	if w := do(sound(nil), "POST", name, wav); w.Code != 404 {
		t.Errorf("no directory, save: %d", w.Code)
	}
}

// SIP accounts are changed on the page only if it has a password; the
// answers never hold one.
func TestAccounts(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "menu.json"), []byte(`{"start":"a","blocks":{"a":{"type":"hangup"}}}`), 0o644)
	p := filepath.Join(dir, "accounts.json")
	os.WriteFile(p, []byte(`{"nodes":{"n":{"accounts":[{"account":"a","user":"u","domain":"d","registrar":"sip:d","password":"hush","scenario":"menu.json"}]}}}`), 0o600)
	store, err := config.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	var no error
	may := func() error { return no }
	reg := node.NewRegistry(node.Config{})
	mux := http.NewServeMux()
	mux.HandleFunc("/api/account", account(reg, store, may))
	mux.HandleFunc("/api/account/delete", deleteAccount(reg, store, may))
	mux.HandleFunc("/api/node/config", editor(reg, may,
		func(r *http.Request) ([]byte, error, error) { return store.Node("n") },
		func(r *http.Request, b []byte) (*config.Change, string, error) {
			c, err := store.SetNode("n", b)
			return c, "n", err
		}))
	do := func(method, path, body string, hdr ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://ctl.test"+path, strings.NewReader(body))
		for i := 0; i+1 < len(hdr); i += 2 {
			r.Header.Set(hdr[i], hdr[i+1])
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if strings.Contains(w.Body.String(), "hush") {
			t.Errorf("%s %s shows the password: %s", method, path, w.Body)
		}
		return w
	}
	const form = `{"preset":"other","account":"b","user":"v","password":"hush2","server":"e.org","scenario":"menu.json"}`

	no = errNoPassword
	for _, path := range []string{"/api/account?node=n", "/api/account/delete?node=n&account=a", "/api/node/config?node=n"} {
		if w := do("POST", path, form); w.Code != 409 || !strings.Contains(w.Body.String(), "WEB_PASSWORD") {
			t.Errorf("%s without a password: %d %q", path, w.Code, w.Body)
		}
	}
	if w := do("GET", "/api/node/config?node=n", ""); w.Code != 200 || w.Header().Get("X-Read-Only") == "" {
		t.Errorf("Config without a password: %d %v", w.Code, w.Header())
	}

	no = nil
	if w := do("GET", "/api/account?node=n&account=a", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"scenarios":["menu.json"],"nodes":["n"]`) {
		t.Errorf("get: %d %q", w.Code, w.Body)
	}
	if w := do("GET", "/api/account?node=n&account=x", ""); w.Code != 404 {
		t.Errorf("no such account: %d", w.Code)
	}
	if w := do("POST", "/api/account?node=n", form, "Origin", "https://evil.example"); w.Code != 403 {
		t.Errorf("cross-site: %d", w.Code)
	}
	if w := do("POST", "/api/account?node=n", `{"preset":"other","nonsense":1}`); w.Code != 400 {
		t.Errorf("unknown field: %d", w.Code)
	}
	if w := do("POST", "/api/account?node=n", form); w.Code != 200 {
		t.Errorf("add: %d %q", w.Code, w.Body)
	}
	if w := do("POST", "/api/account?node=n", form); w.Code != 400 || !strings.Contains(w.Body.String(), "already") {
		t.Errorf("add twice: %d %q", w.Code, w.Body)
	}
	if w := do("POST", "/api/account/delete?node=n&account=a", ""); w.Code != 200 {
		t.Errorf("delete: %d %q", w.Code, w.Body)
	}
	if acc, _, _ := store.File().For("n"); len(acc) != 1 || acc[0].Account != "b" {
		t.Errorf("accounts: %+v", acc)
	}

	page := func(s status) string {
		var b strings.Builder
		if err := statusPage.ExecuteTemplate(&b, "content", s); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	s := status{Snapshot: node.Snapshot{SIPAccounts: 1, Accounts: []node.AccountView{{ID: "a", Node: "n", Registrar: "d", State: "failed", Code: 403}}}}
	if html := page(s); !strings.Contains(html, `data-account="a"`) || !strings.Contains(html, "check the user name and the password") {
		t.Error("no Edit button, or no reason of the failure")
	}
	s.AccountsReadOnly = errNoPassword.Error()
	if html := page(s); strings.Contains(html, `data-account="a"`) || !strings.Contains(html, `data-node="" disabled`) || !strings.Contains(html, "view only: the page has no password") {
		t.Error("accounts can be changed on a page without a password")
	}
}

// The mail settings on the page: without the password, and changed only on a
// page that has one.
func TestMailSettings(t *testing.T) {
	dir := t.TempDir()
	store, err := voicemail.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	file := mail.FileFor(filepath.Join(dir, "accounts.json"))
	s, err := mail.Open(file, mail.Config{}, store, callerName)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	no := errMailNoPassword
	may := func() error { return no }
	h := mailSettings(s, may)
	do := func(method, body string, hdr ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://ctl.test/api/mail", strings.NewReader(body))
		for i := 0; i+1 < len(hdr); i += 2 {
			r.Header.Set(hdr[i], hdr[i+1])
		}
		w := httptest.NewRecorder()
		h(w, r)
		return w
	}
	const form = `{"server":"127.0.0.1:1","user":"me@example.org","password":"hush","from":"","to":"you@example.org","page":"","zone":"Europe/Berlin"}`
	if w := do("POST", form); w.Code != 409 || !strings.Contains(w.Body.String(), "WEB_PASSWORD") {
		t.Errorf("without a password: %d %q", w.Code, w.Body)
	}
	if w := do("GET", ""); !strings.Contains(w.Body.String(), `"can_test":false`) || !strings.Contains(w.Body.String(), "WEB_PASSWORD") {
		t.Errorf("get without a password: %q", w.Body)
	}
	no = nil
	if w := do("POST", form, "Origin", "https://evil.example"); w.Code != 403 {
		t.Errorf("cross-site: %d", w.Code)
	}
	if w := do("POST", `{"server":"x"}`); w.Code != 400 {
		t.Errorf("incomplete: %d %q", w.Code, w.Body)
	}
	if w := do("POST", form); w.Code != 200 {
		t.Errorf("save: %d %q", w.Code, w.Body)
	}
	if w := do("GET", ""); w.Code != 200 || strings.Contains(w.Body.String(), "hush") ||
		!strings.Contains(w.Body.String(), `"on":true`) || !strings.Contains(w.Body.String(), `"read_only":""`) {
		t.Errorf("get: %d %q", w.Code, w.Body)
	}
	w := httptest.NewRecorder()
	mailSettings(nil, may)(w, httptest.NewRequest("GET", "/api/mail", nil))
	if w.Code != 404 {
		t.Errorf("without recordings: %d", w.Code)
	}
	var b strings.Builder
	statusPage.ExecuteTemplate(&b, "content", status{Voicemail: true, MailTo: s.To()})
	if !strings.Contains(b.String(), "mailed to you@example.org") {
		t.Error("the page does not say who gets the mail")
	}
}

func TestScenarioAction(t *testing.T) {
	var may, does error
	h := scenario(func() error { return may }, func(http.ResponseWriter, *http.Request) (string, error) { return "done", does })
	do := func(method, origin string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://ctl.test/api/scenario/add", nil)
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		h(w, r)
		return w
	}
	if w := do("POST", ""); w.Code != 200 || w.Body.String() != "done\n" {
		t.Errorf("%d %q", w.Code, w.Body)
	}
	if w := do("GET", ""); w.Code != 405 {
		t.Errorf("GET: %d", w.Code)
	}
	if w := do("POST", "https://evil.example"); w.Code != 403 {
		t.Errorf("cross-site: %d", w.Code)
	}
	does = errors.New("PIN: 4 to 8 digits")
	if w := do("POST", ""); w.Code != 400 || !strings.Contains(w.Body.String(), "PIN") {
		t.Errorf("%d %q", w.Code, w.Body)
	}
	may = errScenarioNoPassword
	if w := do("POST", ""); w.Code != 409 || !strings.Contains(w.Body.String(), "WEB_PASSWORD") {
		t.Errorf("no password: %d %q", w.Code, w.Body)
	}
}

func TestScenariosTab(t *testing.T) {
	var s status
	s.SoundFiles = true
	store, err := sounds.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.addScenarios([]config.ScenarioFile{
		{File: "/data/a.json", Name: "Used", Base: "a.json", Accounts: []string{"home"}, Doc: []byte(`{"start":"a","blocks":{"a":{"type":"message","name":"Hello","files":["bye.wav"]}}}`)},
		{File: "/data/b.json", Name: "<b>Spare", Base: "b.json", Doc: []byte(`{"start":"a","blocks":{"a":{"type":"message","files":["hello.wav"]}}}`)},
	}, store)
	draw := func() string {
		var b strings.Builder
		if err := statusPage.ExecuteTemplate(&b, "content", s); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	page := draw()
	for _, want := range []string{"New scenario…", "<span>Hello</span>", "not among your sounds: hello.wav", "&lt;b&gt;Spare", "no account yet",
		`data-steps="/api/scenario?file=%2Fdata%2Fa.json" data-note="Answers at home."`,
		`href="/api/scenario?file=%2fdata%2fa.json" download="a.json"`} {
		if !strings.Contains(page, want) {
			t.Errorf("no %q", want)
		}
	}
	if !strings.Contains(page, `data-build="`+pageBuild()+`"`) {
		t.Error("an open page cannot tell that it is another build's")
	}
	if n := strings.Count(page, "/api/scenario/delete"); n != 1 {
		t.Errorf("%d can be deleted, want the unused one", n)
	}
	var whole strings.Builder
	if err := statusPage.ExecuteTemplate(&whole, "page", s); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{stepsJS, `data-prompts="after_hours.wav,`} {
		if !strings.Contains(whole.String(), want) {
			t.Errorf("the page has no %.40q", want)
		}
	}
	s.ScenariosReadOnly = errScenarioNoPassword.Error()
	if page = draw(); strings.Contains(page, "/api/scenario/delete") || strings.Contains(page, "New scenario…") || !strings.Contains(page, "View…") {
		t.Error("changes offered without a password")
	}
}

func TestSpeech(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/voices" {
			w.Write([]byte(`[{"id":"de_DE-x","name":"x","language":"Deutsch"}]`))
			return
		}
		w.Write([]byte("RIFF"))
	}))
	c, err := speech.New(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	ask := func(c *speech.Client, method, body, site string) (int, string) {
		r := httptest.NewRequest(method, "/api/speech", strings.NewReader(body))
		r.Header.Set("Sec-Fetch-Site", site)
		w := httptest.NewRecorder()
		speak(c)(w, r)
		return w.Code, strings.TrimSpace(w.Body.String())
	}
	const hello = `{"text":"Hallo","voice":"de_DE-x"}`
	if code, body := ask(c, "GET", "", "same-origin"); code != 200 || !strings.Contains(body, `"name":"x"`) || !strings.Contains(body, `"max_text":2000`) {
		t.Error("voices:", code, body)
	}
	if code, body := ask(c, "POST", hello, "same-origin"); code != 200 || body != "RIFF" {
		t.Error("speak:", code, body)
	}
	if code, _ := ask(c, "POST", hello, "cross-site"); code != 403 {
		t.Error("from another site:", code)
	}
	if code, body := ask(c, "POST", `{"text":""}`, "same-origin"); code != 400 || body != "enter the text first" {
		t.Error("no text:", code, body)
	}
	if code, _ := ask(nil, "GET", "", "same-origin"); code != 404 {
		t.Error("without a speech server:", code)
	}
	srv.Close()
	if code, body := ask(c, "POST", hello, "same-origin"); code != 502 || strings.Contains(body, "127.0.0.1") {
		t.Error("the server is gone:", code, body)
	}

	for _, has := range []bool{false, true} {
		var b strings.Builder
		if err := statusPage.ExecuteTemplate(&b, "page", status{Speech: has}); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(b.String(), "From text") != has {
			t.Error("From text on the page, with a speech server:", has)
		}
	}
}

// Rooms are added, changed and deleted; an invitation is mailed as the
// control plane wrote it; the status others read has no PIN.
func TestRooms(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "conf.json"), []byte(`{"start":"r","blocks":{"r":{"type":"room","by_pin":true}}}`), 0o644)
	p := filepath.Join(dir, "accounts.json")
	os.WriteFile(p, []byte(`{"nodes":{"n":{"accounts":[{"account":"a","user":"+493012345678","domain":"d","scenario":"conf.json"}]}}}`), 0o600)
	store, err := config.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	var no error
	may := func() error { return no }
	reg := node.NewRegistry(node.Config{})
	mux := http.NewServeMux()
	mux.HandleFunc("/api/room", room(reg, store, may))
	mux.HandleFunc("/api/room/delete", deleteRoom(reg, store, may))
	mux.HandleFunc("/api/room/invitation", invitation(store, nil, may))
	do := func(method, path, body string, hdr ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://ctl.test"+path, strings.NewReader(body))
		for i := 0; i+1 < len(hdr); i += 2 {
			r.Header.Set(hdr[i], hdr[i+1])
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	const form = `{"name":"Family","pin":"482915","listen_pin":"","max_participants":10,` +
		`"host_pin":"661177","wait_for_host":true,"end_after_host_s":30,"record":true}`
	no = errNoPassword
	for _, path := range []string{"/api/room", "/api/room/delete?room=family"} {
		if w := do("POST", path, form); w.Code != 409 {
			t.Errorf("%s without a password: %d", path, w.Code)
		}
	}
	no = nil
	if w := do("POST", "/api/room", form, "Origin", "https://evil.example"); w.Code != 403 {
		t.Errorf("cross-site: %d", w.Code)
	}
	if w := do("POST", "/api/room", `{"name":"x","pin":"1111"}`); w.Code != 400 || !strings.Contains(w.Body.String(), "easy") {
		t.Errorf("easy: %d %q", w.Code, w.Body)
	}
	if w := do("POST", "/api/room", form); w.Code != 200 {
		t.Fatalf("new: %d %q", w.Code, w.Body)
	}
	id := store.Rooms()[0].Room
	if w := do("GET", "/api/room?room="+id, ""); w.Code != 200 || !strings.Contains(w.Body.String(), "482915") {
		t.Errorf("get: %d %q", w.Code, w.Body)
	}
	if w := do("GET", "/api/room?room=x", ""); w.Code != 404 {
		t.Errorf("no such room: %d", w.Code)
	}
	if w := do("GET", "/api/room/invitation?room="+id, ""); w.Code != 200 || !strings.Contains(w.Body.String(), "+493012345678,,482915") ||
		!strings.Contains(w.Body.String(), `"mail":false`) ||
		!strings.Contains(w.Body.String(), `"pin":true`) {
		t.Errorf("invitation: %d %q", w.Code, w.Body)
	}
	for body, code := range map[string]int{
		`{"number":"+493012345678","to":"a@example.org"}`: 409, // no mail
		`{"number":"+1","to":"a@example.org"}`:            400,
	} {
		if w := do("POST", "/api/room/invitation?room="+id, body); w.Code != code {
			t.Errorf("mail %s: %d %q", body, w.Code, w.Body)
		}
	}

	s := status{}
	s.Recent = []node.EndedCall{{ID: "C1", LastRoom: id, Ended: time.Now()}}
	s.Rooms = []node.Room{{Name: id, Node: "n", Members: []node.CallStatus{{ID: "C2", Role: "speaker", Waiting: true}}}}
	s.RoomRecordings = []voicemail.Message{{Node: "n", Mailbox: id, ID: "R1", Participants: 3, DurationMS: 61000}}
	s.addRooms(store.File())
	var b strings.Builder
	if err := statusPage.ExecuteTemplate(&b, "content", s); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"482915", "<td>Family</td>", "1 in room", `data-roomid="` + id + `"`, "661177",
		"music until the host is there · ends when the host leaves", ">recorded</span>", "3 people",
		"/api/room/recording/audio?node=n&amp;mailbox=" + id + "&amp;id=R1", "waiting for the host</span>", `data-confirm="End room Family?`} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	if strings.Contains(b.String(), "on each node") {
		t.Error("a room of one node is shown as split")
	}

	// the same room on a second node, where no number leads: two conversations
	s.ConferenceRooms = nil
	s.Rooms = append(s.Rooms, node.Room{Name: id, Node: "z", Members: []node.CallStatus{{ID: "C3"}, {ID: "C4"}}})
	s.addRooms(store.File())
	if n := s.ConferenceRooms[0].Nodes; len(n) != 2 || n[0].In != 1 || len(n[0].Numbers) != 1 || n[1].In != 2 || len(n[1].Numbers) != 0 {
		t.Errorf("split: %+v", n)
	}
	b.Reset()
	if err := statusPage.ExecuteTemplate(&b, "content", s); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"at most 10 people on each node", "1 in room", "2 in room", "no number leads here now", "49 3012345678"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("the split room lacks %q", want)
		}
	}
	if strings.Contains(b.String(), "3 in room") {
		t.Error("people of two conversations are added up")
	}

	js, _ := json.Marshal(s)
	if strings.Contains(string(js), "482915") || !strings.Contains(string(js), `"name":"Family"`) {
		t.Errorf("status: %s", js)
	}
	if w := do("POST", "/api/room/delete?room="+id, ""); w.Code != 200 || len(store.Rooms()) != 0 {
		t.Errorf("delete: %d %q", w.Code, w.Body)
	}
}

func TestNodesOnly(t *testing.T) {
	say := func(s string) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, s) })
	}
	h := nodesOnly(say("nodes"), say("all"))
	for header, want := range map[string]string{"": "all", "1": "nodes"} {
		r := httptest.NewRequest("GET", "/api/status", nil)
		if header != "" {
			r.Header.Set("X-Tad-Nodes-Only", header)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Body.String() != want {
			t.Errorf("%q: %s", header, w.Body)
		}
	}
}
