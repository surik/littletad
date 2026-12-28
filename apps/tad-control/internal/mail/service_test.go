// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

package mail

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"littletad/tad-control/internal/voicemail"
)

func service(t *testing.T, file string, env Config) (*Service, string) {
	t.Helper()
	dir := t.TempDir()
	st, err := voicemail.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	s, err := Open(file, env, st, func(v voicemail.Message) string { return v.Caller })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	h := httptest.NewTLSServer(nil)
	defer h.Close()
	trust := h.Client().Transport.(*http.Transport).TLSClientConfig
	s.prepare = func(m *Mailer) { m.tls = trust.Clone(); m.tls.ServerName = "example.com" }
	return s, dir
}

func mails(t *testing.T, s *server, n int) []got {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if all := s.all(); len(all) >= n || time.Now().After(end) {
			if len(all) != n {
				t.Fatalf("%d mails, want %d", len(all), n)
			}
			return all
		}
	}
}

// Set on the page, mail goes out at once; changed, off and on again.
func TestService(t *testing.T) {
	file := filepath.Join(t.TempDir(), "mail.json")
	srv := start(t, false, true)
	s, dir := service(t, file, Config{Page: "https://env.example.org"})
	if v := s.View(); v.On || v.Fixed || v.Page != "https://env.example.org" || s.To() != "" || s.Problem() != "" {
		t.Errorf("off: %+v", v)
	}
	c := Config{Server: srv.addr, User: "me@example.org", Password: "hush", To: "you@example.org", Page: "http://pbx:8080", Zone: "Asia/Tokyo"}

	// tried before it is saved
	if err := s.Test(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(file); err == nil || s.View().On {
		t.Error("a test saved the settings")
	}
	at := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	leave(t, dir, "main", id1, at, "RIFFold") // from before mail was on
	if err := s.Set(c); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(file); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("file: %v, %v", st, err)
	}
	if v := s.View(); !v.On || v.Password != "" || v.From != "me@example.org" || v.Page != "http://pbx:8080" {
		t.Errorf("on: %+v", v)
	}
	s.Close()
	now := time.Now()
	leave(t, dir, "main", id2, now, "RIFFnew")
	c.To, c.Password = "other@example.org", "" // the saved one stays
	if err := s.Set(c); err != nil {
		t.Fatal(err)
	}
	all := mails(t, srv, 2)
	if all[1].to[0] != "other@example.org" || !strings.Contains(all[1].body, now.In(time.FixedZone("", 9*3600)).Format("2 Jan 2006, 15:04")+" JST") ||
		!strings.Contains(all[1].body, "http://pbx:8080/#messages") {
		t.Errorf("mail: %+v", all[1])
	}
	srv.mu.Lock()
	if srv.auth != "\x00me@example.org\x00hush" {
		t.Errorf("login %q", srv.auth)
	}
	srv.mu.Unlock()

	// the same after a restart
	again, _ := service(t, file, Config{Zone: "Europe/Berlin"})
	if v := again.View(); !v.On || v.To != "other@example.org" || v.Zone != "Europe/Berlin" || !v.ZoneFixed {
		t.Errorf("restarted: %+v", v)
	}

	// a password does not follow to another server, not in a test either
	evil := start(t, false, true)
	c.Server = evil.addr
	if err := s.Test(t.Context(), c); err == nil || !strings.Contains(err.Error(), "password again") {
		t.Errorf("test: %v", err)
	}
	if err := s.Set(c); err == nil || !strings.Contains(err.Error(), "password again") {
		t.Errorf("set: %v", err)
	}
	if evil.conns != 0 {
		t.Error("connected to the other server")
	}
	for want, f := range map[string]func(*Config){
		"password is missing":  func(c *Config) { c.Password = "" },
		"nobody to send to":    func(c *Config) { c.To = "" },
		"sender":               func(c *Config) { c.User = "me" },
		"address of the page":  func(c *Config) { c.Page = "javascript:alert(1)" },
		"time zone":            func(c *Config) { c.Zone = "Mars" },
		"recipient \"nobody\"": func(c *Config) { c.To = "nobody" },
	} {
		bad := Config{Server: srv.addr, User: "me@example.org", Password: "p", To: "you@example.org"}
		f(&bad)
		fresh, _ := service(t, filepath.Join(t.TempDir(), "mail.json"), Config{})
		if err := fresh.Set(bad); err == nil || !strings.Contains(err.Error(), want) || Sent(err) {
			t.Errorf("%v, want %q", err, want)
		}
	}

	if err := s.Off(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(file); err == nil || s.View().On || s.To() != "" {
		t.Error("not off")
	}
}

// What went wrong, in words.
func TestServiceTestErrors(t *testing.T) {
	srv := start(t, false, true)
	s, _ := service(t, filepath.Join(t.TempDir(), "mail.json"), Config{})
	c := Config{Server: srv.addr, User: "me@example.org", Password: "p", To: "you@example.org"}
	for _, tc := range []struct{ cmd, answer, want string }{
		{"AUTH", "535 no", "refuses the login"},
		{"MAIL", "550 not yours", "send from me@example.org"},
		{"RCPT", "550 who", "does not take mail for this address"},
		{"DATA", "554 spam", "refuses the mail"},
	} {
		srv.say(tc.cmd, tc.answer)
		if err := s.Test(t.Context(), c); err == nil || !Sent(err) || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), tc.answer[:3]) {
			t.Errorf("%s: %v", tc.cmd, err)
		}
		srv.say(tc.cmd, "")
	}
	c.Server = "127.0.0.1:1"
	if err := s.Test(t.Context(), c); err == nil || !strings.Contains(err.Error(), "cannot be reached") {
		t.Errorf("nobody there: %v", err)
	}
	c.Server = "mail.invalid"
	if err := s.Test(t.Context(), c); err == nil || !strings.Contains(err.Error(), "no mail server mail.invalid") {
		t.Errorf("no such name: %v", err)
	}
}

// The environment's settings win and stay; broken saved ones leave mail off.
func TestServiceFixedAndBroken(t *testing.T) {
	file := filepath.Join(t.TempDir(), "mail.json")
	os.WriteFile(file, []byte(`{"server":`), 0o600)
	s, _ := service(t, file, Config{})
	if s.View().On || !strings.Contains(s.Problem(), "cannot be used") {
		t.Errorf("broken: %q", s.Problem())
	}
	srv := start(t, false, false)
	env := Config{Server: srv.addr, Plain: true, From: "tad@example.org", To: "me@example.org"}
	s, _ = service(t, file, env)
	if v := s.View(); !v.On || !v.Fixed || v.To != "me@example.org" {
		t.Errorf("fixed: %+v", v)
	}
	if err := s.Set(Config{}); !errors.Is(err, ErrFixed) {
		t.Errorf("set: %v", err)
	}
	if err := s.Off(); !errors.Is(err, ErrFixed) {
		t.Errorf("off: %v", err)
	}
	if err := s.Test(t.Context(), Config{Server: "evil.example:25"}); err != nil {
		t.Errorf("test: %v", err)
	}
	mails(t, srv, 1)
	if _, err := Open(file, Config{Server: "x"}, nil, nil); err == nil {
		t.Error("bad settings of the environment taken")
	}
}

// A text goes to one address, and only to that.
func TestServiceSend(t *testing.T) {
	srv := start(t, false, true)
	s, _ := service(t, filepath.Join(t.TempDir(), "mail.json"), Config{})
	if err := s.Send(t.Context(), "anna@example.org", "x", "y"); !errors.Is(err, ErrOff) || s.On() {
		t.Errorf("off: %v", err)
	}
	if err := s.Set(Config{Server: srv.addr, User: "me@example.org", Password: "hush", To: "you@example.org"}); err != nil {
		t.Fatal(err)
	}
	for _, to := range []string{"", "anna", "a@example.org, b@example.org", "a@example.org\r\nBcc: b@example.org"} {
		if err := s.Send(t.Context(), to, "x", "y"); err == nil || Sent(err) {
			t.Errorf("%q: %v", to, err)
		}
	}
	if err := s.Send(t.Context(), " anna@example.org ", "Conference call: Äpfel\r\nBcc: b@example.org", "+49 30, PIN 1\n"); err != nil {
		t.Fatal(err)
	}
	m := mails(t, srv, 1)[0]
	if len(m.to) != 1 || !strings.Contains(m.to[0], "anna@example.org") || strings.Contains(m.body, "\nBcc:") {
		t.Errorf("mail: %+v", m)
	}
}
