// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

package bot

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fake is a messaging service in memory.
type fake struct {
	mu     sync.Mutex
	got    func(Event)
	n      int
	msgs   map[string]string // id -> text and buttons
	said   []string
	fail   error // of everything
	old    bool  // messages cannot be deleted any more
	silent bool
}

func (f *fake) Check(context.Context) (Me, error) { return Me{"7", "my_tad_bot"}, f.fail }
func (f *fake) Link(name, code string) string     { return name + "?" + code }
func (f *fake) Run(ctx context.Context, got func(Event), state func(error)) {
	f.mu.Lock()
	f.got = got
	f.mu.Unlock()
	state(nil)
	<-ctx.Done()
}
func (f *fake) put(chat, text string, b []Button) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return "", f.fail
	}
	f.n++
	id := fmt.Sprint(f.n)
	if b != nil {
		f.msgs[id] = show(text, b)
	} else {
		f.said = append(f.said, chat+": "+text)
	}
	return id, nil
}
func show(text string, b []Button) string {
	for _, x := range b {
		text += " [" + x.Text + "]"
	}
	return text
}
func (f *fake) Voice(_ context.Context, chat string, ogg []byte, _ time.Duration, text string, b []Button) (string, error) {
	return f.put(chat, chat+" "+string(ogg)+" "+text, b)
}
func (f *fake) Text(_ context.Context, chat, text string, b []Button) (string, error) {
	return f.put(chat, text, b)
}
func (f *fake) Edit(_ context.Context, chat, id string, voice bool, text string, b []Button) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail == nil {
		f.msgs[id] = show(text, b)
	}
	return f.fail
}
func (f *fake) Delete(_ context.Context, chat, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.old {
		return ErrRefused
	}
	if f.fail == nil {
		delete(f.msgs, id)
	}
	return f.fail
}
func (f *fake) set(err error) { f.mu.Lock(); f.fail = err; f.mu.Unlock() }
func (f *fake) event(e Event) {
	f.mu.Lock()
	got := f.got
	f.mu.Unlock()
	got(e)
}
func (f *fake) running(t *testing.T) {
	t.Helper()
	eventually(t, "not running", func() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.got != nil })
}
func (f *fake) last() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.said) == 0 {
		return ""
	}
	return f.said[len(f.said)-1]
}
func (f *fake) shown(id string) string { f.mu.Lock(); defer f.mu.Unlock(); return f.msgs[id] }

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for range 300 {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal(what)
}

func setup(t *testing.T) (*Service, *fake, string) {
	t.Helper()
	f := &fake{msgs: map[string]string{}}
	path := filepath.Join(t.TempDir(), "x.json")
	s := Open("Test", path, "Europe/Berlin", func(string) (Messenger, error) { return f, nil })
	t.Cleanup(s.Close)
	if w := s.Sync(News{}); w.Messages || s.Summary().On {
		t.Fatal("on without a token")
	}
	if err := s.Connect(t.Context(), " secret ", ""); err != nil {
		t.Fatal(err)
	}
	f.running(t)
	return s, f, path
}

func addChat(t *testing.T, s *Service, f *fake, id, name string) {
	t.Helper()
	if err := s.NewCode(); err != nil {
		t.Fatal(err)
	}
	f.event(Event{Chat: id, Name: name, Text: "/start " + s.View().Code})
	if v := s.View(); v.Code != "" || v.Chats[len(v.Chats)-1].Name != name {
		t.Fatalf("not added: %+v", v)
	}
}

func msg(id string, heard bool) Message {
	return Message{Ref: Ref{"home", "main", id}, From: "+49 30 23125014", At: time.Now().Add(time.Second).UnixMilli(), DurationMS: 23000, Heard: heard}
}

func TestStrangers(t *testing.T) {
	s, f, _ := setup(t)
	for _, text := range []string{"/start", "/messages", "hello", "/start ABCDEFGH", ""} {
		f.event(Event{Chat: "9", Name: "Eve", Text: text})
	}
	s.NewCode()
	f.event(Event{Chat: "9", Name: "Eve", Text: "/start WRONG"})
	f.event(Event{Chat: "9", Name: "Eve", Press: pressDelete, Message: "1"})
	if f.last() != "" || len(s.View().Chats) != 0 {
		t.Fatalf("answered: %q", f.last())
	}
	code := s.View().Code
	f.event(Event{Chat: "1", Name: "Anna\nx", Text: strings.ToLower(code)}) // typed
	if v := s.View(); len(v.Chats) != 1 || v.Chats[0].Name != "Anna x" {
		t.Fatalf("%+v", v)
	}
	f.event(Event{Chat: "9", Name: "Eve", Text: "/start " + code}) // once only
	s.NewCode()
	s.codeUntil = time.Now()
	f.event(Event{Chat: "9", Name: "Eve", Text: "/start " + s.code})
	if len(s.View().Chats) != 1 {
		t.Fatal("an old code works")
	}
}

func TestMessage(t *testing.T) {
	s, f, path := setup(t)
	addChat(t, s, f, "1", "Anna")
	a, old := msg("a", false), msg("old", false)
	old.At = time.Now().Add(-time.Hour).UnixMilli()
	news := News{Messages: []Message{a, old, msg("known", true)}, Mailboxes: []string{"main"}}
	w := s.Sync(news)
	if !w.Messages || len(w.Audio) != 1 || w.Audio[0] != a.Ref {
		t.Fatalf("%+v", w)
	}
	s.Deliver(t.Context(), a.Ref, []byte("ogg"))
	id := fmt.Sprint(f.n)
	if got := f.shown(id); !strings.HasPrefix(got, "1 ogg +49 30 23125014\n") || !strings.HasSuffix(got, " · 0:23 [✓ Heard] [Delete]") {
		t.Fatalf("%q", got)
	}
	n := f.n
	s.Deliver(t.Context(), a.Ref, []byte("ogg")) // not twice
	if w = s.Sync(news); len(w.Audio) != 0 || f.n != n {
		t.Fatalf("again: %+v", w)
	}
	f.event(Event{Chat: "1", Text: "/messages"})
	if !strings.Contains(f.last(), "2 new:") {
		t.Error(f.last())
	}

	// a stranger's button, then theirs
	f.event(Event{Chat: "9", Press: pressHeard, Message: id})
	if w = s.Sync(news); len(w.Heard) != 0 {
		t.Fatal("a stranger")
	}
	f.event(Event{Chat: "1", Press: pressHeard, Message: id})
	eventually(t, "not shown as heard", func() bool { return strings.HasSuffix(f.shown(id), "✓ heard [Delete]") })
	for range 2 { // until it is so
		if w = s.Sync(news); len(w.Heard) != 1 || w.Heard[0] != a.Ref {
			t.Fatalf("%+v", w)
		}
	}
	news.Messages[0].Heard = true
	for i := range news.Messages { // Sync sorts
		news.Messages[i].Heard = true
	}
	if w = s.Sync(news); len(w.Heard) != 0 {
		t.Fatalf("%+v", w)
	}

	f.event(Event{Chat: "1", Press: pressAsk, Message: id})
	if !strings.HasSuffix(f.shown(id), "[Yes, delete] [Keep it]") {
		t.Fatal(f.shown(id))
	}
	f.event(Event{Chat: "1", Press: pressKeep, Message: id})
	if !strings.HasSuffix(f.shown(id), "✓ heard [Delete]") {
		t.Fatal(f.shown(id))
	}

	// another program with the same file, as after a restart
	s.Close()
	f.got = nil
	s = Open("Test", path, "", func(string) (Messenger, error) { return f, nil })
	defer s.Close()
	f.running(t)
	s.Sync(news)
	f.event(Event{Chat: "1", Press: pressDelete, Message: id})
	eventually(t, "still there", func() bool { return f.shown(id) == "" })
	if w = s.Sync(news); len(w.Delete) != 1 || len(w.Audio) != 0 {
		t.Fatalf("%+v", w)
	}
	if w = s.Sync(News{Messages: []Message{}}); len(w.Delete) != 0 {
		t.Fatalf("%+v", w)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
		t.Error(st.Mode())
	}
}

func TestDeletedOnThePage(t *testing.T) {
	for _, old := range []bool{false, true} {
		s, f, _ := setup(t)
		addChat(t, s, f, "1", "Anna")
		a := msg("a", false)
		s.Sync(News{Messages: []Message{a}})
		s.Deliver(t.Context(), a.Ref, []byte("ogg"))
		id := fmt.Sprint(f.n)
		f.old = old
		s.Sync(News{}) // the control plane has just started: it says nothing
		time.Sleep(50 * time.Millisecond)
		if f.shown(id) == "" {
			t.Fatal("gone too early")
		}
		s.Sync(News{Messages: []Message{}})
		eventually(t, "still there", func() bool {
			got := f.shown(id)
			return !old && got == "" || old && strings.HasSuffix(got, "Deleted on LittleTAD")
		})
	}
}

func TestMailboxes(t *testing.T) {
	s, f, _ := setup(t)
	addChat(t, s, f, "1", "Anna")
	addChat(t, s, f, "2", "Ben")
	if err := s.SetMailboxes("2", []string{"sales"}); err != nil {
		t.Fatal(err)
	}
	a, b := msg("a", false), msg("b", false)
	b.Mailbox = "sales"
	s.Sync(News{Messages: []Message{a, b}})
	if v := s.View(); strings.Join(v.Mailboxes, " ") != "main sales" || v.Chats[0].Mailboxes != nil {
		t.Fatalf("%+v", v)
	}
	n := f.n
	s.Deliver(t.Context(), a.Ref, []byte("ogg"))
	if f.n != n+1 {
		t.Fatal("main went to sales")
	}
	s.Deliver(t.Context(), b.Ref, nil) // cannot be read
	if got := f.shown(fmt.Sprint(f.n)); f.n != n+3 || !strings.Contains(got, "mailbox sales") || !strings.Contains(got, "only on the page") {
		t.Fatalf("%d %q", f.n, got)
	}
	if s.RemoveChat(t.Context(), "1"); len(s.View().Chats) != 1 || !strings.Contains(f.last(), "no more") {
		t.Fatal(f.last())
	}
}

func TestNotice(t *testing.T) {
	s, f, path := setup(t)
	if s.View().Notice {
		t.Fatal("not the default")
	}
	addChat(t, s, f, "1", "Anna")
	a, b := msg("a", false), msg("b", false)
	b.At++
	news := func(heard bool) News {
		a.Heard = heard
		return News{Messages: []Message{a, b}, Mailboxes: []string{"main"}, Page: "https://pbx.example.org/"}
	}
	if w := s.Sync(news(false)); len(w.Audio) != 1 {
		t.Fatalf("%+v", w)
	}
	n := f.n
	if err := s.SetNotice(true); err != nil || !s.View().Notice {
		t.Fatal(err)
	}
	s.Deliver(t.Context(), a.Ref, []byte("ogg")) // it was on its way
	if w := s.Sync(news(false)); len(w.Audio) != 0 {
		t.Fatalf("%+v", w)
	}
	id, second := fmt.Sprint(n+1), fmt.Sprint(n+2)
	eventually(t, "no notices", func() bool { return f.shown(second) != "" })
	if got := f.shown(id); !strings.HasPrefix(got, "New message\n") || !strings.HasSuffix(got, " · 0:23\nhttps://pbx.example.org/#messages [✓ Heard] [Delete]") {
		t.Fatalf("%q", got)
	}
	f.event(Event{Chat: "1", Text: "/messages"})
	if !strings.Contains(f.last(), "2 new:") {
		t.Error(f.last())
	}
	s.Sync(news(true))
	eventually(t, "not heard", func() bool { return strings.HasSuffix(f.shown(id), "✓ heard [Delete]") })
	s.Sync(news(true))
	time.Sleep(50 * time.Millisecond)
	f.mu.Lock()
	all := fmt.Sprint(f.msgs, f.said)
	sent := len(f.msgs)
	f.mu.Unlock()
	if sent != 2 || strings.Contains(all, "23125014") || strings.Contains(all, "ogg") {
		t.Fatal(all)
	}

	// it stays so with a new token, and after a restart
	if err := s.Connect(t.Context(), "other", ""); err != nil || !s.View().Notice {
		t.Fatal(err)
	}
	s.Close()
	s = Open("Test", path, "", func(string) (Messenger, error) { return f, nil })
	defer s.Close()
	if !s.View().Notice {
		t.Fatal("forgotten")
	}

	// and back: the next one comes with its recording
	if err := s.SetNotice(false); err != nil {
		t.Fatal(err)
	}
	c := msg("c", false)
	if w := s.Sync(News{Messages: []Message{a, b, c}}); len(w.Audio) != 1 || w.Audio[0] != c.Ref {
		t.Fatalf("%+v", w)
	}
}

func TestNoticeFails(t *testing.T) {
	s, f, _ := setup(t)
	addChat(t, s, f, "1", "Anna")
	s.SetNotice(true)
	f.set(errors.New("no route"))
	news := News{Messages: []Message{msg("a", false)}}
	s.Sync(news)
	eventually(t, "no problem", func() bool { return s.Summary().Problem == "Test cannot be reached" })
	f.set(nil)
	n := f.n
	s.Sync(news)
	time.Sleep(50 * time.Millisecond)
	if f.n != n {
		t.Fatal("does not wait")
	}
	s.mu.Lock()
	s.down.next = time.Now()
	s.mu.Unlock()
	s.Sync(news)
	eventually(t, "not sent", func() bool { return s.Summary().Problem == "" && f.shown(fmt.Sprint(n+1)) != "" })
}

func TestFailures(t *testing.T) {
	s, f, _ := setup(t)
	addChat(t, s, f, "1", "Anna")
	a := msg("a", false)
	news := News{Messages: []Message{a}}
	s.Sync(news)
	f.set(errors.New("no route"))
	s.Deliver(t.Context(), a.Ref, []byte("ogg"))
	if w := s.Sync(news); len(w.Audio) != 0 || s.Summary().Problem != "Test cannot be reached" {
		t.Fatalf("%+v %q", w, s.Summary().Problem)
	}
	s.down.next = time.Now()
	f.set(ErrBlocked)
	s.Deliver(t.Context(), a.Ref, []byte("ogg"))
	if w := s.Sync(news); len(w.Audio) != 0 || s.Summary().Problem != "Anna has blocked the bot" {
		t.Fatalf("%+v %q", w, s.Summary().Problem)
	}
	f.set(nil)
	f.event(Event{Chat: "1", Text: "/start"})
	if w := s.Sync(news); len(w.Audio) != 1 || s.Summary().Problem != "" {
		t.Fatalf("%+v %q", w, s.Summary().Problem)
	}
	s.Deliver(t.Context(), a.Ref, []byte("ogg"))
	if w := s.Sync(news); len(w.Audio) != 0 {
		t.Fatalf("%+v", w)
	}

	f.set(ErrToken)
	if err := s.Connect(t.Context(), "other", ""); !errors.Is(err, ErrInvalid) || len(s.View().Chats) != 1 {
		t.Fatal(err)
	}
	f.set(nil)
	if err := s.Connect(t.Context(), "other", ""); err != nil || len(s.View().Chats) != 1 {
		t.Fatal("the same bot, and the chats are gone", err)
	}
	if err := s.Off(); err != nil || s.Summary().On || len(s.View().Chats) != 0 {
		t.Fatal(err, s.View())
	}
	if _, err := os.Stat(s.path); err == nil {
		t.Fatal("the token is still there")
	}
}

func TestStatus(t *testing.T) {
	s, f, _ := setup(t)
	addChat(t, s, f, "1", "Anna")
	ask := func() string { f.event(Event{Chat: "1", Text: "/status"}); return f.last() }
	s.Sync(News{Health: Health{Nodes: 2, Online: 2, Accounts: 3, Registered: 3}})
	if got := ask(); !strings.Contains(got, "All is well.\n2 of 2 nodes") {
		t.Error(got)
	}
	s.Sync(News{Health: Health{Problems: []string{"node home is not connected"}, Nodes: 2, Online: 1}})
	if got := ask(); !strings.Contains(got, "⚠️ node home is not connected\n1 of 2") {
		t.Error(got)
	}
	s.heard = time.Now().Add(-time.Minute)
	if got := ask(); !strings.Contains(got, "does not answer") {
		t.Error(got)
	}
}
