// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

package node

import (
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"littletad/tad-control/internal/proto"
)

// A call that ended is there after a restart, with all the page shows.
func TestCallLogSurvivesRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "calls.jsonl")
	open := func() *Registry {
		l, err := OpenCallLog(path, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		return NewRegistry(Config{Tokens: map[string]string{"n1": "secret"}, Calls: l,
			Configure: proto.Configure{DialAllow: []string{"^sip:"}}})
	}
	reg := open()
	srv := httptest.NewServer(reg)
	defer srv.Close()
	f := connect(t, srv)
	f.send(proto.Envelope{Kind: proto.KindEvent, Event: "call.incoming", Seq: 1, Call: "C1",
		Data: raw(proto.Incoming{Account: "acc", Line: "main", From: "+49301", Called: "+4930", Driver: "node"})})
	f.send(proto.Envelope{Kind: proto.KindEvent, Event: "call.ended", Seq: 2, Call: "C1",
		Data: raw(proto.CallEvent{Reason: "remote_hangup", Code: 200,
			CDR: &proto.CDR{Account: "acc", NoMessage: "silence"}})})
	was := waitSnap(t, reg, "call ended", func(s Snapshot) bool { return len(s.Recent) == 1 }).Recent[0]

	if was.NoMessage != "silence" {
		t.Errorf("no message: %+v", was)
	}

	now := open().Snapshot().Recent
	if len(now) != 1 {
		t.Fatalf("after a restart: %+v", now)
	}
	if !now[0].Ended.Equal(was.Ended.Truncate(time.Millisecond)) || !now[0].Started.Equal(was.Started.Truncate(time.Millisecond)) {
		t.Errorf("times: %+v, were %+v", now[0], was)
	}
	now[0].Ended, now[0].Started, now[0].Talk = was.Ended, was.Started, was.Talk
	if now[0] != was {
		t.Errorf("%+v, was %+v", now[0], was)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", st.Mode())
	}
}

// Old calls go, on opening and later; a line cut short by a crash does no
// harm; the page gets the newest ones, newest first.
func TestCallLogTrim(t *testing.T) {
	path := filepath.Join(t.TempDir(), "calls.jsonl")
	line := func(id string, ago time.Duration) string {
		return fmt.Sprintf(`{"call":%q,"node":"n","ended":%d,"reason":"x"}`+"\n", id, time.Now().Add(-ago).UnixMilli())
	}
	text := line("old", 91*24*time.Hour)
	for i := 0; i < recentMax+5; i++ {
		text += line(fmt.Sprint("c", i), time.Hour)
	}
	if err := os.WriteFile(path, []byte(text+`{"call":"cut","no`), 0o600); err != nil {
		t.Fatal(err)
	}
	l, err := OpenCallLog(path, 90*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.add(EndedCall{ID: "new", Ended: time.Now()}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if s := string(b); strings.Contains(s, `"old"`) || strings.Contains(s, `"cut"`) || strings.Count(s, "\n") != recentMax+6 {
		t.Errorf("file:\n%s", s)
	}
	calls := NewRegistry(Config{Calls: l}).Snapshot().Recent
	if len(calls) != recentMax || calls[0].ID != "new" || calls[1].ID != "c24" {
		t.Errorf("recent: %+v", calls)
	}

	// what is past its time while the control plane runs
	l.keep = time.Minute
	if n := len(NewRegistry(Config{Calls: l}).Snapshot().Recent); n != 1 {
		t.Errorf("%d calls on the page, only the new one is young enough", n)
	}
	l.trimmed = time.Now().Add(-25 * time.Hour)
	if err := l.add(EndedCall{ID: "next", Ended: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); strings.Count(string(b), "\n") != 2 {
		t.Errorf("after a day:\n%s", b)
	}
}
