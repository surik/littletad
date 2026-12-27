// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

package mail

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	netmail "net/mail"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"littletad/tad-control/internal/voicemail"
)

const (
	id1 = "01a2942c-0000-7000-8000-000000000001"
	id2 = "01a2942c-0000-7000-8000-000000000002"
)

type got struct {
	to   []string
	body string
}

// server is a mail server that takes what it is told to.
type server struct {
	addr   string
	tls    *tls.Config
	mu     sync.Mutex
	mail   []got
	auth   string
	refuse map[string]string // command or recipient -> answer
	conns  int
}

func start(t *testing.T, direct, starttls bool) *server {
	t.Helper()
	h := httptest.NewTLSServer(nil) // for its certificate, of example.com
	t.Cleanup(h.Close)
	s := &server{tls: &tls.Config{Certificates: h.TLS.Certificates}, refuse: map[string]string{}}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	s.addr = l.Addr().String()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			if direct {
				c = tls.Server(c, s.tls)
			}
			go s.serve(c, starttls)
		}
	}()
	return s
}

func (s *server) serve(c net.Conn, starttls bool) {
	defer func() { c.Close() }()
	s.mu.Lock()
	s.conns++
	s.mu.Unlock()
	r := bufio.NewReader(c)
	say := func(l string) { io.WriteString(c, l+"\r\n") }
	say("220 mx.example.com")
	var to []string
	for {
		l, err := r.ReadString('\n')
		if err != nil {
			return
		}
		l = strings.TrimSpace(l)
		verb, arg, _ := strings.Cut(l, " ")
		s.mu.Lock()
		no := s.refuse[verb]
		if no == "" {
			no = s.refuse[arg]
		}
		s.mu.Unlock()
		if no != "" {
			say(no)
			continue
		}
		switch verb {
		case "EHLO":
			if starttls {
				say("250-mx.example.com\r\n250-STARTTLS\r\n250 AUTH PLAIN")
			} else {
				say("250-mx.example.com\r\n250 AUTH PLAIN")
			}
		case "STARTTLS":
			say("220 go")
			c = tls.Server(c, s.tls)
			r, starttls = bufio.NewReader(c), false
		case "AUTH":
			b, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(arg, "PLAIN "))
			s.mu.Lock()
			s.auth = string(b)
			s.mu.Unlock()
			say("235 ok")
		case "RCPT":
			to = append(to, strings.Trim(strings.TrimPrefix(arg, "TO:"), "<>"))
			say("250 ok")
		case "DATA":
			say("354 go")
			var b strings.Builder
			for {
				l, err := r.ReadString('\n')
				if err != nil {
					return
				}
				if l == ".\r\n" {
					break
				}
				b.WriteString(strings.TrimPrefix(l, "."))
			}
			s.mu.Lock()
			s.mail = append(s.mail, got{to, b.String()})
			s.mu.Unlock()
			to = nil
			say("250 taken")
		case "QUIT":
			say("221 bye")
			return
		default:
			say("250 ok")
		}
	}
}

func (s *server) all() []got {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]got(nil), s.mail...)
}

func (s *server) say(cmd, answer string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refuse[cmd] = answer
}

func leave(t *testing.T, dir, mailbox, id string, at time.Time, audio string) {
	t.Helper()
	b := filepath.Join(dir, "n1", "voicemail", mailbox)
	if err := os.MkdirAll(b, 0o755); err != nil {
		t.Fatal(err)
	}
	for ext, text := range map[string]string{".wav": audio,
		".json": fmt.Sprintf(`{"caller":"+4930123","called":"+4930999","at":%d,"duration_ms":65000}`, at.UnixMilli())} {
		if err := os.WriteFile(filepath.Join(b, id+ext), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func mailer(t *testing.T, s *server, cfg Config) (*Mailer, *voicemail.Store, string) {
	t.Helper()
	dir := t.TempDir()
	st, err := voicemail.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Server = s.addr
	if cfg.From == "" {
		cfg.From = "tad@example.org"
	}
	if cfg.To == "" {
		cfg.To = "me@example.org"
	}
	m, err := New(cfg, st, func(v voicemail.Message) string { return v.Caller })
	if err != nil {
		t.Fatal(err)
	}
	h := httptest.NewTLSServer(nil)
	defer h.Close()
	m.tls = h.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	m.tls.ServerName = "example.com"
	return m, st, dir
}

func TestMail(t *testing.T) {
	for name, c := range map[string]struct{ direct, starttls bool }{"STARTTLS": {false, true}, "TLS": {true, false}} {
		t.Run(name, func(t *testing.T) {
			s := start(t, c.direct, c.starttls)
			m, st, dir := mailer(t, s, Config{User: "u", Password: "p", To: "me@example.org, you@example.org,home=b@example.org", Page: "https://pbx.example.org"})
			m.direct = c.direct
			now := time.Now()
			audio := "RIFF" + strings.Repeat("\x00\x01.\r\n", 100)
			leave(t, dir, "main", id1, now.Add(-time.Minute), audio)
			leave(t, dir, "home", id2, now, "RIFF2")
			m.pass(t.Context(), now)
			m.pass(t.Context(), now.Add(time.Hour)) // once only
			all := s.all()
			if len(all) != 2 || strings.Join(all[0].to, " ") != "me@example.org you@example.org" || strings.Join(all[1].to, " ") != "b@example.org" {
				t.Fatalf("mails %+v, problem %q", all, m.Problem())
			}
			if s.auth != "\x00u\x00p" {
				t.Errorf("login %q", s.auth)
			}
			for _, v := range st.List() {
				if !v.Mailed || v.Heard {
					t.Errorf("%+v", v)
				}
			}
			msg, err := netmail.ReadMessage(strings.NewReader(all[0].body))
			if err != nil {
				t.Fatal(err)
			}
			if h := msg.Header; h.Get("Subject") != "Message from +4930123, 1:05" || h.Get("Message-ID") != "<"+id1+"@example.org>" ||
				h.Get("From") != `"LittleTAD" <tad@example.org>` || h.Get("Auto-Submitted") != "auto-generated" {
				t.Errorf("headers %v", h)
			}
			_, p, _ := mime.ParseMediaType(msg.Header.Get("Content-Type"))
			parts := multipart.NewReader(msg.Body, p["boundary"])
			text, err := parts.NextPart()
			if err != nil {
				t.Fatal(err)
			}
			b, _ := io.ReadAll(text)
			for _, want := range []string{"+4930123", "+4930999", "1:05", "main", "https://pbx.example.org/#messages"} {
				if !strings.Contains(string(b), want) {
					t.Errorf("text lacks %s: %s", want, b)
				}
			}
			wav, err := parts.NextPart()
			if err != nil {
				t.Fatal(err)
			}
			b, err = io.ReadAll(base64.NewDecoder(base64.StdEncoding, wav))
			if err != nil || string(b) != audio || !strings.HasSuffix(wav.FileName(), ".wav") {
				t.Errorf("recording %q %v %s", b, err, wav.FileName())
			}
		})
	}
}

// What cannot be sent is tried again, less and less often; the page says
// why. One bad mail does not hold up the others, a server that is down all.
func TestRetry(t *testing.T) {
	s := start(t, false, true)
	m, _, dir := mailer(t, s, Config{User: "u", Password: "p", To: "me@example.org,home=bad@example.org"})
	now := time.Now()
	leave(t, dir, "home", id1, now.Add(-time.Minute), "RIFF1")
	leave(t, dir, "main", id2, now, "RIFF2")

	s.say("AUTH", "535 wrong password")
	m.pass(t.Context(), now)
	if s.conns != 1 || !strings.Contains(m.Problem(), "535") {
		t.Fatalf("%d connections, problem %q", s.conns, m.Problem())
	}
	m.pass(t.Context(), now.Add(30*time.Second))
	if s.conns != 1 {
		t.Error("tried again at once")
	}
	s.say("AUTH", "")
	s.say("TO:<bad@example.org>", "550 nobody here")
	now = now.Add(61 * time.Second)
	m.pass(t.Context(), now)
	if all := s.all(); len(all) != 1 || all[0].to[0] != "me@example.org" || !strings.Contains(m.Problem(), "550") {
		t.Fatalf("mails %+v, problem %q", all, m.Problem())
	}
	m.pass(t.Context(), now.Add(61*time.Second)) // refused again
	s.say("TO:<bad@example.org>", "")
	m.pass(t.Context(), now.Add(122*time.Second)) // the wait is 2 minutes now
	if len(s.all()) != 1 {
		t.Error("the wait does not grow")
	}
	m.pass(t.Context(), now.Add(182*time.Second))
	if len(s.all()) != 2 || m.Problem() != "" {
		t.Errorf("%d mails, problem %q", len(s.all()), m.Problem())
	}
}

// Messages from before mail was turned on are not mailed, those left while
// the control plane was away are; turning it off forgets the date.
func TestSince(t *testing.T) {
	s := start(t, false, true)
	m, st, dir := mailer(t, s, Config{})
	leave(t, dir, "main", id1, time.Now().Add(-time.Hour), "RIFF1")
	run := func() {
		ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
		defer cancel()
		m.Run(ctx)
	}
	run()
	if len(s.all()) != 0 {
		t.Fatal("an old message was mailed")
	}
	leave(t, dir, "main", id2, time.Now(), "RIFF2")
	m.since = time.Time{}
	run()
	if len(s.all()) != 1 {
		t.Fatalf("%d mails, problem %q", len(s.all()), m.Problem())
	}
	if err := st.NoMail(); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Hour).Truncate(time.Millisecond)
	if got, err := st.MailSince(later); err != nil || !got.Equal(later) {
		t.Errorf("%v %v", got, err)
	}
}

// Without TLS nothing is sent, a password least of all.
func TestNoTLS(t *testing.T) {
	s := start(t, false, false)
	m, _, dir := mailer(t, s, Config{User: "u", Password: "p"})
	leave(t, dir, "main", id1, time.Now(), "RIFF")
	m.pass(t.Context(), time.Now())
	if s.auth != "" || len(s.all()) != 0 || !strings.Contains(m.Problem(), "TLS") {
		t.Errorf("auth %q, %d mails, problem %q", s.auth, len(s.all()), m.Problem())
	}
	// a certificate of somebody else
	s = start(t, false, true)
	m, _, dir = mailer(t, s, Config{User: "u", Password: "p"})
	m.tls.ServerName = "mail.example.net"
	leave(t, dir, "main", id1, time.Now(), "RIFF")
	m.pass(t.Context(), time.Now())
	if s.auth != "" || len(s.all()) != 0 || !strings.Contains(m.Problem(), "certificate") {
		t.Errorf("auth %q, %d mails, problem %q", s.auth, len(s.all()), m.Problem())
	}
}

// A caller's name cannot add headers or recipients.
func TestCallerInHeaders(t *testing.T) {
	s := start(t, false, true)
	m, _, dir := mailer(t, s, Config{})
	m.caller = func(voicemail.Message) string { return "Ann\u00e4\r\nBcc: x@example.net\r\n\r\nhi\xff" }
	leave(t, dir, "main", id1, time.Now(), "RIFF")
	m.pass(t.Context(), time.Now())
	all := s.all()
	if len(all) != 1 {
		t.Fatal(m.Problem())
	}
	msg, err := netmail.ReadMessage(strings.NewReader(all[0].body))
	if err != nil {
		t.Fatal(err)
	}
	sub, err := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
	if msg.Header.Get("Bcc") != "" || err != nil || !strings.HasPrefix(sub, "Message from Annä Bcc: x@example.net") {
		t.Errorf("%v %q %v", msg.Header, sub, err)
	}
}

func TestConfig(t *testing.T) {
	ok := Config{Server: "mail.example.org:587", From: "tad@example.org", To: "a@example.org"}
	if _, err := New(ok, nil, nil); err != nil {
		t.Error(err)
	}
	for name, f := range map[string]func(*Config){
		"no port":     func(c *Config) { c.Server = "mail.example.org" },
		"no sender":   func(c *Config) { c.From = "" },
		"nobody":      func(c *Config) { c.To = " , " },
		"recipient":   func(c *Config) { c.To = "main=nobody" },
		"no password": func(c *Config) { c.User = "u" },
		"plain":       func(c *Config) { c.Plain, c.User, c.Password = true, "u", "secret" },
	} {
		c := ok
		f(&c)
		if _, err := New(c, nil, nil); err == nil || strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: %v", name, err)
		}
	}
}
