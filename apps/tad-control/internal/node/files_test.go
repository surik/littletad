// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

package node

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"

	"littletad/tad-control/internal/proto"
	"littletad/tad-control/internal/voicemail"
)

func TestFilesAreForNodes(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x.wav")
	os.WriteFile(p, []byte("sound"), 0o644)
	open := func(name string) (*os.File, error) {
		if name != "a/x.wav" {
			return nil, os.ErrNotExist
		}
		return os.Open(p)
	}
	tokens := map[string]string{"n1": "secret", "n2": "other"}
	for _, c := range []struct {
		name, node, auth, path string
		tokens                 map[string]string
		proxied                bool
		want                   int
	}{
		{"with its token", "n1", "Bearer secret", "sounds/a/x.wav", tokens, true, 200},
		{"another's token", "n1", "Bearer other", "sounds/a/x.wav", tokens, true, 401},
		{"no token", "n1", "", "sounds/a/x.wav", tokens, false, 401},
		{"an unknown node", "n9", "Bearer secret", "sounds/a/x.wav", tokens, true, 401},
		{"an unknown node, no token", "n9", "", "sounds/a/x.wav", tokens, false, 401},
		{"no node", "", "Bearer secret", "sounds/a/x.wav", tokens, true, 400},
		{"no tokens, same network", "n1", "", "sounds/a/x.wav", nil, false, 200},
		{"no tokens, through a proxy", "n1", "", "sounds/a/x.wav", nil, true, 403},
		{"no such sound", "n1", "Bearer secret", "sounds/b.wav", tokens, true, 404},
		{"no such thing", "n1", "Bearer secret", "api/status", tokens, true, 404},
	} {
		req := httptest.NewRequest("GET", "/v1/node/"+c.path, nil)
		req.Header.Set("Tad-Node", c.node)
		req.Header.Set("Authorization", c.auth)
		if c.proxied {
			req.Header.Set("X-Forwarded-For", "192.0.2.7")
		}
		w := httptest.NewRecorder()
		NewRegistry(Config{Tokens: c.tokens}).Files(open, nil).ServeHTTP(w, req)
		if w.Code != c.want || (w.Body.String() == "sound") != (c.want == http.StatusOK) {
			t.Errorf("%s: %d %q, want %d", c.name, w.Code, w.Body, c.want)
		}
	}
}

func TestRecordingsOfRemoteNodes(t *testing.T) {
	var got, from string
	answer := error(nil)
	h := NewRegistry(Config{}).Files(nil, func(node, file string, size int64, body io.Reader) error {
		b, err := io.ReadAll(body)
		if err != nil || int64(len(b)) != size {
			return errors.Join(err, errors.New("not all of it"))
		}
		got, from = file+"="+string(b), node
		return answer
	})
	srv := httptest.NewServer(h)
	defer srv.Close()
	put := func(body io.Reader) (int, string) {
		t.Helper()
		req, _ := http.NewRequest("PUT", srv.URL+"/v1/node/recordings/rooms/team/x.wav", body)
		req.Header.Set("Tad-Node", "home")
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		return r.StatusCode, string(b)
	}
	if code, _ := put(strings.NewReader("abc")); code != 204 || got != "rooms/team/x.wav=abc" || from != "home" {
		t.Errorf("%d %s from %s", code, got, from)
	}
	if code, _ := put(io.MultiReader(strings.NewReader("abc"))); code != 411 {
		t.Errorf("of no length: %d", code)
	}
	// what the node makes of them: files.c, refused()
	for err, want := range map[error]int{
		voicemail.ErrName: 400, voicemail.ErrExists: 409, voicemail.ErrNoAudio: 412, voicemail.ErrSize: 413,
		voicemail.ErrContent: 422, voicemail.ErrBusy: 503,
		&os.PathError{Op: "write", Path: "/secret/path", Err: syscall.ENOSPC}: 507,
		errors.New("/secret/path"): 500,
	} {
		answer = err
		if code, text := put(strings.NewReader("abc")); code != want || strings.Contains(text, "secret") {
			t.Errorf("%v: %d %s", err, code, text)
		}
	}
}

func TestSoundsOfRemoteNodes(t *testing.T) {
	var messages atomic.Int32
	messages.Store(12)
	var list atomic.Value
	list.Store([]proto.SoundFile{{File: "a.wav", SHA256: "1", Bytes: 1}})
	reg := NewRegistry(Config{
		Sounds:       func() []proto.SoundFile { return list.Load().([]proto.SoundFile) },
		ConfigureFor: func(string) proto.Configure { return proto.Configure{} },
		Mailboxes:    func(node string) map[string]int { return map[string]int{node: int(messages.Load())} },
	})
	srv := httptest.NewServer(reg)
	defer srv.Close()
	join := func(id, files string) *fakeNode {
		conn, err := dial(t, srv, proto.Subprotocol)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		f := &fakeNode{t, conn}
		f.send(proto.Envelope{Kind: proto.KindHello, Data: raw(map[string]any{
			"proto": proto.Version, "node_id": id, "files": files})})
		f.recv()
		return f
	}
	take := func(f *fakeNode) string {
		t.Helper()
		m := f.recv()
		if m.Op != "node.configure" {
			t.Fatalf("%+v", m)
		}
		f.send(proto.Envelope{Kind: proto.KindAck, ID: m.ID})
		var d map[string]json.RawMessage
		json.Unmarshal(m.Data, &d)
		return string(d["sounds"])
	}
	if s := take(join("here", "shared")); s != "" {
		t.Errorf("a node with the directory got %s", s)
	}
	far := join("far", "remote")
	boxes := func() string {
		t.Helper()
		m := far.recv()
		if m.Op != "node.mailboxes" {
			t.Fatalf("%+v", m)
		}
		far.send(proto.Envelope{Kind: proto.KindAck, ID: m.ID})
		return string(m.Data)
	}
	if b := boxes(); b != `{"mailboxes":{"far":12}}` {
		t.Error(b)
	}
	if s := take(far); !strings.Contains(s, "a.wav") {
		t.Errorf("sounds: %q", s)
	}
	configured := func() bool {
		n := reg.remotes()[0]
		n.cfgmu.Lock()
		defer n.cfgmu.Unlock()
		return n.sounds != nil
	}
	waitFor(t, configured)

	// the same: nothing is sent. None left: an empty list, not no list
	reg.SyncFiles(context.Background())
	messages.Store(11)
	list.Store([]proto.SoundFile{})
	done := make(chan struct{})
	go func() { reg.SyncFiles(context.Background()); close(done) }()
	if b := boxes(); b != `{"mailboxes":{"far":11}}` {
		t.Error(b)
	}
	if s := take(far); s != "[]" {
		t.Errorf("after the last was deleted: %q", s)
	}
	<-done

	far.send(proto.Envelope{Kind: proto.KindEvent, Event: "node.sounds", Data: raw(map[string]any{
		"files": 2, "missing": []map[string]string{{"file": "b.wav", "error": "no room"}}})})
	snap := waitSnap(t, reg, "the problem", func(s Snapshot) bool { return len(s.Problems) == 1 })
	if p := snap.Problems[0]; p.Kind != "sounds" || p.Node != "far" || p.Files[0] != "b.wav" || p.Why != "no room" {
		t.Errorf("%+v", p)
	}
	far.send(proto.Envelope{Kind: proto.KindEvent, Event: "node.sounds", Data: raw(map[string]any{
		"files": 2, "missing": []any{}})})
	waitSnap(t, reg, "no problem", func(s Snapshot) bool { return len(s.Problems) == 0 })
}
