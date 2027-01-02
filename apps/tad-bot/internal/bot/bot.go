// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

// Package bot brings the messages callers leave into chats. It has all that is
// the same for every messaging service; a Messenger is one of them.
//
// The control plane has the messages. Every few seconds it says which there are
// (Sync), and is told what people did with them in the chats, and which
// recording is wanted. So nothing is lost while one of the two is away: a chat
// is made to look like the list, whenever the list comes.
package bot

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// Ref names a message.
type Ref struct {
	Node    string `json:"node"`
	Mailbox string `json:"mailbox"`
	ID      string `json:"id"`
}

func (r Ref) key() string { return r.Node + "/" + r.Mailbox + "/" + r.ID }

// Message is a message a caller left.
type Message struct {
	Ref
	From       string `json:"from"` // who, in words
	At         int64  `json:"at"`   // unix, ms
	DurationMS int64  `json:"duration_ms"`
	Heard      bool   `json:"heard"`
}

// Health is how the control plane is, for /status.
type Health struct {
	Problems   []string `json:"problems"`
	Nodes      int      `json:"nodes"`
	Online     int      `json:"online"`
	Accounts   int      `json:"accounts"`
	Registered int      `json:"registered"`
	Calls      int      `json:"calls"`
}

// News is what the control plane says.
type News struct {
	Messages  []Message `json:"messages"` // null: not said
	Mailboxes []string  `json:"mailboxes"`
	Health    Health    `json:"health"`
	Page      string    `json:"page"` // its address, if it is known
}

// Wishes is the answer. Heard and Delete are repeated until the messages say
// that it is done.
type Wishes struct {
	Messages bool  `json:"messages"` // somebody wants them: say which there are
	Audio    []Ref `json:"audio"`    // recordings to send
	Heard    []Ref `json:"heard"`
	Delete   []Ref `json:"delete"`
}

// Chat is somebody who gets messages.
type Chat struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Who       string   `json:"who,omitempty"`
	Mailboxes []string `json:"mailboxes"`         // null: all, also those to come
	Since     int64    `json:"since"`             // unix, ms; older messages are not sent
	Blocked   bool     `json:"blocked,omitempty"` // by them
}

func (c Chat) wants(mailbox string) bool {
	return c.Mailboxes == nil || slices.Contains(c.Mailboxes, mailbox)
}

// sent is a message in a chat.
type sent struct {
	Ref
	Chat  string `json:"chat"`
	As    string `json:"as"` // its id there
	Text  string `json:"text"`
	Voice bool   `json:"voice"`
	Heard bool   `json:"heard"` // it says so
}

// state is what is kept in a file, with the token: for its owner only.
type state struct {
	Token string `json:"token"`
	Me    Me     `json:"me"`
	Zone  string `json:"zone"`
	Chats []Chat `json:"chats"`
	// Notice: chats are only told that there is a message. Who called, and the
	// recording, never go to the service.
	Notice bool             `json:"notice,omitempty"`
	Sent   map[string]*sent `json:"sent"` // by chat and message
	// done in a chat, and not yet by the control plane
	Heard  map[string]Ref `json:"heard"`
	Delete map[string]Ref `json:"delete"`
}

func (s *state) fill() {
	if s.Sent == nil {
		s.Sent = map[string]*sent{}
	}
	if s.Heard == nil {
		s.Heard = map[string]Ref{}
	}
	if s.Delete == nil {
		s.Delete = map[string]Ref{}
	}
}

func (s *state) chat(id string) *Chat {
	for i := range s.Chats {
		if s.Chats[i].ID == id {
			return &s.Chats[i]
		}
	}
	return nil
}

func sentKey(chat string, r Ref) string { return chat + " " + r.key() }

const (
	codeFor    = 10 * time.Minute
	firstRetry = 10 * time.Second
	lastRetry  = 10 * time.Minute
	away       = 30 * time.Second // the control plane, if it says nothing for so long
	reqTimeout = 30 * time.Second
	sendTime   = 2 * time.Minute
	maxListed  = 20
)

// Service is the bot at one messaging service. It is off until it has a token.
type Service struct {
	title string // of the service, for people
	path  string
	zone  string // fixed by the environment, or ""
	open  func(token string) (Messenger, error)

	op      sync.Mutex // one change of the settings at a time
	sending sync.Mutex // one recording at a time
	wake    chan struct{}

	mu        sync.Mutex
	st        state
	m         Messenger // nil: off
	stop      func()
	broken    string // the saved settings cannot be used
	code      string // adds a chat
	codeUntil time.Time

	news   News
	list   map[string]Message
	heard  time.Time // from the control plane
	down   *try      // sending does not work
	tries  map[string]*try
	sendP  string // problems: sending,
	pollP  string // asking for events,
	savedP string // and writing the file
}

type try struct {
	next time.Time
	wait time.Duration
}

func later(t *try, err error) *try {
	if t == nil {
		t = &try{wait: firstRetry}
	} else {
		t.wait = min(2*t.wait, lastRetry)
	}
	var r RetryError
	if errors.As(err, &r) {
		t.next = time.Now().Add(r.After)
	} else {
		t.next = time.Now().Add(t.wait)
	}
	return t
}

func (t *try) waits() bool { return t != nil && time.Now().Before(t.next) }

// Open starts the bot if path has a token. zone is that of the times in chats;
// "" leaves it to the settings.
func Open(title, path, zone string, open func(token string) (Messenger, error)) *Service {
	s := &Service{title: title, path: path, zone: zone, open: open, wake: make(chan struct{}, 1), tries: map[string]*try{}}
	b, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(b, &s.st)
	}
	s.st.fill()
	if err == nil && s.st.Token != "" {
		var m Messenger
		if m, err = open(s.st.Token); err == nil {
			s.start(m)
			slog.Info("bot started", "service", title, "bot", s.st.Me.Name, "chats", len(s.st.Chats))
		}
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		slog.Error("the saved settings cannot be used", "service", title, "err", err)
		s.broken = "the saved settings cannot be used: see the log of the bot"
	}
	return s
}

func (s *Service) start(m Messenger) {
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Go(func() {
		m.Run(ctx, func(e Event) { s.event(ctx, m, e) }, func(err error) {
			s.mu.Lock()
			defer s.mu.Unlock()
			was := s.pollP
			if s.pollP = ""; err != nil {
				s.pollP = s.explain(err)
			}
			if was != s.pollP && err != nil {
				slog.Warn("bot cannot ask for news", "service", s.title, "err", err)
			}
		})
	})
	wg.Go(func() { s.work(ctx, m) })
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m, s.broken, s.pollP, s.sendP = m, "", "", ""
	s.down, s.tries = nil, map[string]*try{}
	s.stop = func() { cancel(); wg.Wait() }
}

// Close stops the bot; its settings stay.
func (s *Service) Close() {
	s.mu.Lock()
	stop := s.stop
	s.m, s.stop = nil, nil
	s.mu.Unlock()
	if stop != nil {
		stop()
	}
}

// save writes the state; s.mu is held.
func (s *Service) save() error {
	err := writeFile(s.path, s.st)
	if s.savedP = ""; err != nil {
		slog.Error("the bot's state is not saved: after a restart messages may come twice", "service", s.title, "err", err)
		s.savedP = "the bot cannot write its directory: see its log"
	}
	return err
}

func writeFile(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*") // 0600
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(append(b, '\n')); err == nil {
		err = tmp.Sync()
	}
	if e := tmp.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// explain says in words what does not work.
func (s *Service) explain(err error) string {
	switch {
	case errors.Is(err, ErrToken):
		return s.title + " does not know this token"
	case errors.Is(err, ErrTwice):
		return "another program uses this bot, too: make one for LittleTAD alone"
	case errors.As(err, &RetryError{}):
		return s.title + " wants the bot to wait"
	case errors.Is(err, ErrRefused):
		return s.title + " refuses it: " + err.Error()
	}
	return s.title + " cannot be reached"
}

// Sync takes in what the control plane says, and answers what is to do.
func (s *Service) Sync(n News) Wishes {
	s.mu.Lock()
	defer s.mu.Unlock()
	known := n.Messages != nil
	if !known {
		n.Messages = s.news.Messages
	}
	n.Mailboxes = slices.Clone(n.Mailboxes)
	for _, m := range n.Messages { // also those no scenario has any more
		if !slices.Contains(n.Mailboxes, m.Mailbox) {
			n.Mailboxes = append(n.Mailboxes, m.Mailbox)
		}
	}
	slices.Sort(n.Mailboxes)
	s.news, s.heard = n, time.Now()
	w := Wishes{Messages: s.m != nil && len(s.st.Chats) > 0}
	if !w.Messages {
		s.list, s.news.Messages = nil, nil
		return w
	}
	if !known {
		return w
	}
	slices.SortStableFunc(s.news.Messages, func(a, b Message) int { return int(a.At - b.At) })
	s.list = map[string]Message{}
	for _, m := range n.Messages {
		s.list[m.key()] = m
	}
	changed := false
	for k, r := range s.st.Heard {
		if m, ok := s.list[k]; !ok || m.Heard {
			delete(s.st.Heard, k)
			changed = true
			continue
		}
		w.Heard = append(w.Heard, r)
	}
	for k, r := range s.st.Delete {
		if _, ok := s.list[k]; !ok {
			delete(s.st.Delete, k)
			changed = true
			continue
		}
		w.Delete = append(w.Delete, r)
	}
	if changed {
		s.save()
	}
	waiting := false
	for _, m := range s.news.Messages {
		for _, c := range s.st.Chats {
			if !s.toSend(m, c) {
				continue
			}
			waiting = true
			if !s.st.Notice && w.Audio == nil && !s.down.waits() && !s.tries[sentKey(c.ID, m.Ref)].waits() {
				w.Audio = []Ref{m.Ref} // one at a time, the oldest first
			}
		}
	}
	if !waiting {
		s.down, s.sendP, s.tries = nil, "", map[string]*try{}
	}
	select {
	case s.wake <- struct{}{}:
	default:
	}
	return w
}

// toSend: the chat wants the message and does not have it; s.mu is held.
func (s *Service) toSend(m Message, c Chat) bool {
	_, deleted := s.st.Delete[m.key()]
	return !deleted && !m.Heard && !c.Blocked && c.wants(m.Mailbox) && m.At >= c.Since && s.st.Sent[sentKey(c.ID, m.Ref)] == nil
}

// Deliver sends a recording to everybody who waits for it. An empty one could
// not be read: then they are told of the message.
func (s *Service) Deliver(ctx context.Context, r Ref, ogg []byte) { s.deliver(ctx, r, ogg, false) }

// notices tells the chats of messages, if that is all they get.
func (s *Service) notices(ctx context.Context) {
	s.mu.Lock()
	var todo []Ref
	if s.st.Notice && !s.down.waits() && s.list != nil {
		for _, m := range s.news.Messages {
			if slices.ContainsFunc(s.st.Chats, func(c Chat) bool { return s.toSend(m, c) && !s.tries[sentKey(c.ID, m.Ref)].waits() }) {
				todo = append(todo, m.Ref)
			}
		}
	}
	s.mu.Unlock()
	for _, r := range todo {
		if ctx.Err() != nil || !s.deliver(ctx, r, nil, true) {
			return
		}
	}
}

// deliver says whether to go on with the next message.
func (s *Service) deliver(ctx context.Context, r Ref, ogg []byte, notice bool) bool {
	s.sending.Lock()
	defer s.sending.Unlock()
	s.mu.Lock()
	m, there := s.list[r.key()]
	msgr := s.m
	chats := slices.Clone(s.st.Chats)
	s.mu.Unlock()
	if !there || msgr == nil {
		return true
	}
	for _, c := range chats {
		s.mu.Lock()
		if s.m != msgr || s.st.Notice != notice { // turned off, another bot, or the other way of telling
			s.mu.Unlock()
			return false
		}
		now := s.st.chat(c.ID)
		ok := now != nil && s.toSend(m, *now) && !(notice && s.tries[sentKey(c.ID, r)].waits())
		text := s.describe(m)
		s.mu.Unlock()
		if !ok {
			continue
		}
		e := &sent{Ref: r, Chat: c.ID, Text: text, Voice: len(ogg) > 0}
		to, cancel := context.WithTimeout(ctx, sendTime)
		var err error
		if e.Voice {
			e.As, err = msgr.Voice(to, c.ID, ogg, time.Duration(m.DurationMS)*time.Millisecond, text, buttons(false))
		}
		if !e.Voice || errors.Is(err, ErrRefused) {
			if err != nil {
				slog.Warn("the recording is refused, sending only who called", "service", s.title, "message", r.ID, "err", err)
			}
			if e.Voice = false; !notice {
				e.Text += "\nThe recording is only on the page."
			} else if page := strings.TrimRight(s.page(), "/"); page != "" {
				e.Text += "\n" + page + "/#messages"
			}
			e.As, err = msgr.Text(to, c.ID, e.Text, buttons(false))
		}
		cancel()
		if !s.delivered(e, err) {
			return false
		}
	}
	return true
}

func (s *Service) page() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.news.Page
}

// delivered notes the outcome, and says whether to go on with the next chat.
func (s *Service) delivered(e *sent, err error) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := sentKey(e.Chat, e.Ref)
	c := s.st.chat(e.Chat)
	switch {
	case c == nil: // removed meanwhile
	case err == nil:
		s.st.Sent[k] = e
		s.down, s.sendP = nil, ""
		delete(s.tries, k)
		s.save()
		slog.Info("message sent", "service", s.title, "node", e.Node, "mailbox", e.Mailbox, "message", e.ID)
	case errors.Is(err, ErrBlocked):
		c.Blocked = true
		s.save()
		slog.Warn("somebody has blocked the bot", "service", s.title, "err", err)
	case errors.Is(err, ErrRefused):
		s.tries[k] = later(s.tries[k], err)
		s.sendP = s.explain(err)
		slog.Warn("message refused", "service", s.title, "message", e.ID, "err", err, "again_in", s.tries[k].wait.String())
	default:
		s.down = later(s.down, err)
		s.sendP = s.explain(err)
		slog.Warn("message not sent", "service", s.title, "message", e.ID, "err", err, "again_in", s.down.wait.String())
		return false
	}
	return true
}

// work makes the messages in the chats look like those the control plane has.
func (s *Service) work(ctx context.Context, m Messenger) {
	var wait *try
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		}
		s.notices(ctx)
		if wait.waits() {
			continue
		}
		if err := s.update(ctx, m); err != nil && ctx.Err() == nil {
			wait = later(wait, err)
			slog.Warn("messages in chats not updated", "service", s.title, "err", err, "again_in", wait.wait.String())
		} else {
			wait = nil
		}
	}
}

func (s *Service) update(ctx context.Context, m Messenger) error {
	type change struct {
		key  string
		e    sent
		gone bool
	}
	var todo []change
	s.mu.Lock()
	if s.list != nil {
		for k, e := range s.st.Sent {
			msg, there := s.list[e.key()]
			_, del := s.st.Delete[e.key()]
			_, heard := s.st.Heard[e.key()]
			if !there || del {
				todo = append(todo, change{k, *e, true})
			} else if !e.Heard && (msg.Heard || heard) {
				todo = append(todo, change{k, *e, false})
			}
		}
	}
	s.mu.Unlock()
	for _, c := range todo {
		to, cancel := context.WithTimeout(ctx, reqTimeout)
		var err error
		if c.gone {
			err = m.Delete(to, c.e.Chat, c.e.As)
			if errors.Is(err, ErrRefused) { // too old for that
				err = m.Edit(to, c.e.Chat, c.e.As, c.e.Voice, c.e.Text+"\nDeleted on LittleTAD", nil)
			}
		} else {
			err = m.Edit(to, c.e.Chat, c.e.As, c.e.Voice, c.e.Text+"\n✓ heard", buttons(true))
		}
		cancel()
		if err != nil && !errors.Is(err, ErrRefused) && !errors.Is(err, ErrBlocked) {
			return err
		}
		s.mu.Lock()
		if c.gone {
			delete(s.st.Sent, c.key)
		} else if e := s.st.Sent[c.key]; e != nil {
			e.Heard = true
		}
		s.save()
		s.mu.Unlock()
	}
	return nil
}

// what the buttons say when they are pressed
const (
	pressHeard  = "heard"
	pressAsk    = "ask"
	pressKeep   = "keep"
	pressDelete = "delete"
)

func buttons(heard bool) []Button {
	b := []Button{{"Delete", pressAsk}}
	if !heard {
		b = append([]Button{{"✓ Heard", pressHeard}}, b...)
	}
	return b
}

// event is something a person did. Whoever is not in the list gets no answer,
// unless they have the code.
func (s *Service) event(ctx context.Context, m Messenger, e Event) {
	ctx, cancel := context.WithTimeout(ctx, reqTimeout)
	defer cancel()
	say := func(text string) {
		if _, err := m.Text(ctx, e.Chat, text, nil); err != nil {
			slog.Warn("answer not sent", "service", s.title, "err", err)
		}
	}
	word, rest, _ := strings.Cut(strings.TrimSpace(e.Text), " ")
	word = strings.ToLower(word)
	code := strings.ToUpper(strings.TrimSpace(rest))
	if word != "/start" {
		code = strings.ToUpper(strings.TrimSpace(e.Text))
	}

	s.mu.Lock()
	c := s.st.chat(e.Chat)
	if c == nil {
		if s.code == "" || code != s.code || time.Now().After(s.codeUntil) {
			s.mu.Unlock()
			return
		}
		s.code = ""
		s.st.Chats = append(s.st.Chats, Chat{ID: e.Chat, Name: clean(e.Name), Who: clean(e.Who), Since: time.Now().UnixMilli()})
		s.save()
		s.mu.Unlock()
		slog.Info("chat added", "service", s.title)
		say("This chat gets the messages people leave now. Nobody else can use this bot, unless you add them on the page.\n\n" + help)
		return
	}
	if c.Blocked != e.Blocked {
		c.Blocked = e.Blocked
		s.save()
	}
	if e.Blocked {
		s.mu.Unlock()
		return
	}
	if e.Press != "" {
		s.press(ctx, m, e) // unlocks
		return
	}
	var text string
	switch {
	case word == "":
	case word == "/messages":
		text = s.newMessages(*c)
	case word == "/status":
		text = s.status()
	case word == "/start":
		text = "This chat gets the messages people leave.\n\n" + help
	default:
		text = help
	}
	s.mu.Unlock()
	if text != "" {
		say(text)
	}
}

const help = "/messages: what is new\n/status: nodes and accounts"

// press is a button below a message; s.mu is held, and released.
func (s *Service) press(ctx context.Context, m Messenger, p Event) {
	var e *sent
	for _, x := range s.st.Sent {
		if x.Chat == p.Chat && x.As == p.Message {
			e = x
		}
	}
	if e == nil {
		s.mu.Unlock()
		return
	}
	c := *e
	switch p.Press {
	case pressHeard:
		s.st.Heard[e.key()] = e.Ref
	case pressDelete:
		s.st.Delete[e.key()] = e.Ref
	}
	if p.Press == pressHeard || p.Press == pressDelete {
		s.save()
		s.mu.Unlock()
		select {
		case s.wake <- struct{}{}:
		default:
		}
		return
	}
	s.mu.Unlock()
	b, text := buttons(c.Heard), c.Text
	if c.Heard {
		text += "\n✓ heard"
	}
	if p.Press == pressAsk {
		b = []Button{{"Yes, delete", pressDelete}, {"Keep it", pressKeep}}
	}
	if err := m.Edit(ctx, c.Chat, c.As, c.Voice, text, b); err != nil {
		slog.Warn("buttons not changed", "service", s.title, "err", err)
	}
}

// describe is the text below a voice message, or the notice; s.mu is held.
func (s *Service) describe(m Message) string {
	if s.st.Notice {
		return "New message\n" + s.line(m)
	}
	from := clean(m.From)
	if from == "" {
		from = "unknown caller"
	}
	return from + "\n" + s.line(m)
}

func (s *Service) line(m Message) string {
	sec := (m.DurationMS + 500) / 1000
	t := fmt.Sprintf("%s · %d:%02d", time.UnixMilli(m.At).In(s.location()).Format("Mon 2 Jan, 15:04"), sec/60, sec%60)
	if len(s.news.Mailboxes) > 1 || m.Mailbox != "main" {
		t += " · mailbox " + m.Mailbox
	}
	return t
}

func (s *Service) location() *time.Location {
	zone := s.zone
	if zone == "" {
		zone = s.st.Zone
	}
	if l, err := time.LoadLocation(zone); err == nil {
		return l
	}
	return time.UTC
}

// clean is a name somebody made up, for one line.
func clean(s string) string {
	s = strings.Join(strings.FieldsFunc(strings.ToValidUTF8(s, "?"), func(r rune) bool { return r < ' ' || r == 0x7f }), " ")
	if r := []rune(s); len(r) > 120 {
		s = string(r[:120]) + "…"
	}
	return s
}

func (s *Service) newMessages(c Chat) string {
	if s.list == nil || time.Since(s.heard) > away {
		return "The control plane does not answer."
	}
	var lines []string
	for _, m := range slices.Backward(s.news.Messages) {
		_, heard := s.st.Heard[m.key()]
		_, del := s.st.Delete[m.key()]
		if c.wants(m.Mailbox) && !m.Heard && !heard && !del {
			if s.st.Notice {
				lines = append(lines, s.line(m))
			} else {
				lines = append(lines, strings.ReplaceAll(s.describe(m), "\n", ", "))
			}
		}
	}
	n := len(lines)
	if n == 0 {
		return "No new messages."
	}
	if n > maxListed {
		lines = append(lines[:maxListed], fmt.Sprintf("and %d more", n-maxListed))
	}
	return fmt.Sprintf("%d new:\n%s", n, strings.Join(lines, "\n"))
}

func (s *Service) status() string {
	if time.Since(s.heard) > away {
		return "⚠️ The control plane does not answer."
	}
	h := s.news.Health
	text := "All is well."
	if len(h.Problems) > 0 {
		text = "⚠️ " + strings.Join(h.Problems, "\n⚠️ ")
	}
	return text + fmt.Sprintf("\n%d of %d nodes connected · %d of %d accounts registered · calls now: %d",
		h.Online, h.Nodes, h.Registered, h.Accounts, h.Calls)
}

/* the settings, for the page */

// ErrInvalid is about what was asked for.
var ErrInvalid = errors.New("invalid")

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrInvalid}, a...)...)
}

// Summary is the bot in short.
type Summary struct {
	Title   string   `json:"title"`
	On      bool     `json:"on"`
	To      []string `json:"to"` // names
	Problem string   `json:"problem,omitempty"`
}

func (s *Service) Summary() Summary {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.summary()
}

func (s *Service) summary() Summary {
	v := Summary{Title: s.title, On: s.m != nil, To: []string{}}
	for _, p := range []string{s.broken, s.savedP, s.pollP, s.sendP} {
		if v.Problem == "" {
			v.Problem = p
		}
	}
	for _, c := range s.st.Chats {
		v.To = append(v.To, c.Name)
		if c.Blocked && v.Problem == "" {
			v.Problem = c.Name + " has blocked the bot"
		}
	}
	return v
}

// View is all but the token.
type View struct {
	Summary
	Bot       string   `json:"bot,omitempty"`
	Notice    bool     `json:"notice"`
	Chats     []Chat   `json:"chats"`
	Mailboxes []string `json:"mailboxes"`
	Code      string   `json:"code,omitempty"`
	Link      string   `json:"link,omitempty"`
}

func (s *Service) View() View {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := View{Summary: s.summary(), Bot: s.st.Me.Name, Notice: s.st.Notice, Chats: append([]Chat{}, s.st.Chats...), Mailboxes: append([]string{}, s.news.Mailboxes...)}
	if s.m != nil && s.code != "" && time.Now().Before(s.codeUntil) {
		v.Code, v.Link = s.code, s.m.Link(s.st.Me.Name, s.code)
	}
	return v
}

// Connect uses another token from now on. The chats stay if it is that of the
// same bot.
func (s *Service) Connect(ctx context.Context, token, zone string) error {
	s.op.Lock()
	defer s.op.Unlock()
	if _, err := time.LoadLocation(zone); err != nil {
		zone = ""
	}
	m, err := s.open(strings.TrimSpace(token))
	if err != nil {
		return invalid("%v", err)
	}
	ctx, cancel := context.WithTimeout(ctx, reqTimeout)
	defer cancel()
	me, err := m.Check(ctx)
	if err != nil {
		slog.Warn("bot not connected", "service", s.title, "err", err)
		return invalid("%s", s.explain(err))
	}
	s.mu.Lock()
	was := s.st
	if was.Me.ID != me.ID {
		s.st = state{Notice: was.Notice}
		s.st.fill()
	}
	s.st.Token, s.st.Me, s.st.Zone = strings.TrimSpace(token), me, zone
	err = s.save()
	if err != nil {
		s.st = was
	}
	s.mu.Unlock()
	if err != nil {
		return err
	}
	s.Close()
	s.start(m)
	slog.Info("bot connected", "service", s.title, "bot", me.Name)
	return nil
}

// Off forgets the token and the chats.
func (s *Service) Off() error {
	s.op.Lock()
	defer s.op.Unlock()
	if err := os.Remove(s.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	s.mu.Lock()
	s.st, s.list, s.code = state{}, nil, ""
	s.st.fill()
	s.mu.Unlock()
	s.Close()
	s.mu.Lock()
	s.broken, s.savedP, s.pollP, s.sendP = "", "", "", ""
	s.mu.Unlock()
	os.Remove(s.path) // something may have been saved until Close
	slog.Info("bot turned off", "service", s.title)
	return nil
}

// letters of a code: none that looks like another
const letters = "23456789ABCDEFGHJKLMNPQRSTUVWXYZ"

// NewCode makes the code that adds a chat, once.
func (s *Service) NewCode() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m == nil {
		return invalid("the bot is not connected")
	}
	b := make([]byte, 8)
	rand.Read(b)
	for i := range b {
		b[i] = letters[int(b[i])%len(letters)]
	}
	s.code, s.codeUntil = string(b), time.Now().Add(codeFor)
	return nil
}

// NoCode takes it back.
func (s *Service) NoCode() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.code = ""
}

// SetMailboxes says which a chat gets; nil: all.
func (s *Service) SetMailboxes(chat string, boxes []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.st.chat(chat)
	if c == nil {
		return invalid("there is no such chat any more")
	}
	c.Mailboxes = boxes
	return s.save()
}

// SetNotice says whether chats are only told that there is a message. What was
// sent before stays as it is.
func (s *Service) SetNotice(on bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m == nil {
		return invalid("the bot is not connected")
	}
	was := s.st.Notice
	s.st.Notice = on
	err := s.save()
	if err != nil {
		s.st.Notice = was
	}
	return err
}

// RemoveChat: nothing more goes there. What was sent stays.
func (s *Service) RemoveChat(ctx context.Context, chat string) error {
	s.mu.Lock()
	c, m := s.st.chat(chat), s.m
	if c == nil {
		s.mu.Unlock()
		return nil
	}
	blocked := c.Blocked
	s.st.Chats = slices.DeleteFunc(s.st.Chats, func(c Chat) bool { return c.ID == chat })
	for k, e := range s.st.Sent {
		if e.Chat == chat {
			delete(s.st.Sent, k)
		}
	}
	err := s.save()
	s.mu.Unlock()
	if m != nil && !blocked {
		ctx, cancel := context.WithTimeout(ctx, reqTimeout)
		defer cancel()
		if _, err := m.Text(ctx, chat, "This chat gets no more messages.", nil); err != nil {
			slog.Warn("goodbye not sent", "service", s.title, "err", err)
		}
	}
	return err
}

// Test sends every chat a text.
func (s *Service) Test(ctx context.Context) error {
	s.mu.Lock()
	m, chats := s.m, slices.Clone(s.st.Chats)
	s.mu.Unlock()
	if m == nil || len(chats) == 0 {
		return invalid("add a chat first")
	}
	ctx, cancel := context.WithTimeout(ctx, reqTimeout)
	defer cancel()
	for _, c := range chats {
		if _, err := m.Text(ctx, c.ID, "This is a test. Messages people leave come here.", nil); err != nil {
			slog.Warn("test not sent", "service", s.title, "err", err)
			if errors.Is(err, ErrBlocked) {
				return invalid("%s has blocked the bot", c.Name)
			}
			return invalid("%s", s.explain(err))
		}
	}
	return nil
}
