// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

package mail

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	netmail "net/mail"
	"net/textproto"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"littletad/tad-control/internal/config"
	"littletad/tad-control/internal/voicemail"
)

// ErrFixed: the environment sets the mail, not the page.
var ErrFixed = errors.New("mail is set by the deployment (SMTP_SERVER …): change it there")

// ErrOff: there is no mail to send with.
var ErrOff = errors.New("mail is not set up (Messages, Mail settings)")

// testTimeout bounds a test mail: somebody waits for the answer.
const testTimeout = 40 * time.Second

// Load gives the settings that apply: those of the environment, if it names a
// server, else those the page has saved at path. Without either the server is
// empty. fixed says that they are the environment's.
func Load(path string, env Config) (cfg Config, fixed bool, err error) {
	if env.Server != "" {
		return env, true, nil
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Config{}, false, nil
	}
	if err != nil {
		return Config{}, false, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return Config{}, false, fmt.Errorf("%s: %w", path, err)
	}
	if env.Zone != "" {
		cfg.Zone = env.Zone
	}
	return cfg, false, nil
}

// Service is the mail as it is set now; the page can change it while the
// control plane runs. A nil Service has none.
type Service struct {
	path   string
	env    Config
	fixed  bool
	store  *voicemail.Store
	caller func(voicemail.Message) string

	op sync.Mutex // one change at a time

	mu     sync.Mutex
	cfg    Config
	cur    *Mailer // nil: off
	stop   func()  // ends cur and waits for it
	broken string  // why the saved settings are not used

	prepare func(*Mailer) // for tests
}

// Open starts mailing the messages in store if the mail is set. Settings of
// the environment must be right; saved ones that are not leave the mail off,
// with a Problem.
func Open(path string, env Config, store *voicemail.Store, caller func(voicemail.Message) string) (*Service, error) {
	s := &Service{path: path, env: env, store: store, caller: caller}
	cfg, fixed, err := Load(path, env)
	s.fixed = fixed
	var m *Mailer
	if err == nil && cfg.Server != "" {
		m, err = New(cfg, store, caller)
	}
	switch {
	case err != nil && fixed:
		return nil, err
	case err != nil:
		slog.Error("mail: the saved settings cannot be used", "err", err)
		s.broken = "the saved settings cannot be used: " + err.Error()
	case m == nil:
		if err := store.NoMail(); err != nil {
			slog.Warn("mail: cannot forget when it was turned on", "err", err)
		}
	default:
		s.start(cfg, m)
	}
	return s, nil
}

// start replaces the running mailer by m (nil: none).
func (s *Service) start(cfg Config, m *Mailer) {
	s.Close()
	var stop func()
	if m != nil {
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { m.Run(ctx); close(done) }()
		stop = func() { cancel(); <-done }
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cfg, s.cur, s.stop, s.broken = cfg, m, stop, ""
}

// Close stops mailing.
func (s *Service) Close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	stop := s.stop
	s.stop = nil
	s.mu.Unlock()
	if stop != nil {
		stop()
	}
}

func (s *Service) now() (Config, *Mailer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg, s.cur
}

// Problem is why mail is not getting out, "" if it is, or is off.
func (s *Service) Problem() string {
	if s == nil {
		return ""
	}
	_, m := s.now()
	if m != nil {
		return m.Problem()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.broken
}

// To is who gets the mail, as it was entered, "" if it is off.
func (s *Service) To() string {
	if s == nil {
		return ""
	}
	cfg, _ := s.now()
	return cfg.To
}

// View is the mail for the page: all but the password.
type View struct {
	Config
	On        bool `json:"on"`
	Fixed     bool `json:"fixed"`      // by the environment
	ZoneFixed bool `json:"zone_fixed"` // likewise
}

func (s *Service) View() View {
	cfg, m := s.now()
	v := View{Config: cfg, On: m != nil, Fixed: s.fixed, ZoneFixed: s.env.Zone != ""}
	v.Password = ""
	if v.Page == "" {
		v.Page = s.env.Page
	}
	if v.ZoneFixed {
		v.Zone = s.env.Zone
	}
	return v
}

// Writable says why the settings cannot be saved, nil if they can.
func (s *Service) Writable() error {
	if s.fixed {
		return ErrFixed
	}
	return config.Writable(s.path)
}

// complete puts in what the form leaves out, and checks the rest. A saved
// password stays with its server: whoever can use the page must not be able to
// have it sent to one of theirs.
func (s *Service) complete(c Config) (Config, *Mailer, error) {
	for _, f := range []*string{&c.Server, &c.User, &c.From, &c.To, &c.Page, &c.Zone} {
		*f = strings.TrimSpace(*f)
	}
	c.Plain = false
	if c.Server != "" && !strings.Contains(c.Server, ":") {
		c.Server += ":587"
	}
	saved, _ := s.now()
	switch {
	case c.User == "":
		c.Password = ""
	case c.Password != "":
	case saved.Password == "":
		return c, nil, errors.New("the password is missing")
	case c.Server != saved.Server:
		return c, nil, errors.New("the server is another one: enter the password again")
	default:
		c.Password = saved.Password
	}
	if c.From == "" {
		c.From = c.User
	}
	if c.Page != "" {
		if u, err := url.Parse(c.Page); err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" {
			return c, nil, fmt.Errorf("address of the page %q: as https://pbx.example.org", c.Page)
		}
	}
	if s.env.Zone != "" {
		c.Zone = s.env.Zone
	}
	m, err := New(c, s.store, s.caller)
	if err == nil && s.prepare != nil {
		s.prepare(m)
	}
	return c, m, err
}

// Set saves the settings and mails with them from now on.
func (s *Service) Set(c Config) error {
	s.op.Lock()
	defer s.op.Unlock()
	if err := s.Writable(); err != nil {
		return err
	}
	c, m, err := s.complete(c)
	if err != nil {
		return err
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	if err := config.WriteFile(s.path, append(b, '\n')); err != nil {
		return err
	}
	s.start(c, m)
	return nil
}

// Off turns mail off and forgets the settings.
func (s *Service) Off() error {
	s.op.Lock()
	defer s.op.Unlock()
	if err := s.Writable(); err != nil {
		return err
	}
	if err := os.Remove(s.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	s.start(Config{}, nil)
	return s.store.NoMail()
}

// Test sends a test mail with the settings of the form, or, if the
// environment sets them, with those.
func (s *Service) Test(ctx context.Context, c Config) error {
	_, m := s.now()
	if !s.fixed {
		var err error
		if _, m, err = s.complete(c); err != nil {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, testTimeout)
	defer cancel()
	if err := m.Test(ctx); err != nil {
		return sendError{m.explain(err), err}
	}
	return nil
}

// Send mails a text to one address, with the settings that apply.
func (s *Service) Send(ctx context.Context, to, subject, text string) error {
	if s == nil || !s.On() {
		return ErrOff
	}
	addr, err := netmail.ParseAddress(strings.TrimSpace(to))
	if err != nil {
		return errors.New("type one e-mail address, as anna@example.org")
	}
	_, m := s.now()
	ctx, cancel := context.WithTimeout(ctx, testTimeout)
	defer cancel()
	now := time.Now()
	b, err := m.build([]string{addr.Address}, fmt.Sprintf("room-%d", now.UnixNano()), now, oneLine(subject), text, nil, "")
	if err != nil {
		return err
	}
	if err := m.send(ctx, []string{addr.Address}, b); err != nil {
		return sendError{m.explain(err), err}
	}
	return nil
}

// On says whether there is mail.
func (s *Service) On() bool {
	if s == nil {
		return false
	}
	_, m := s.now()
	return m != nil
}

// sendError says in words why a mail did not get out, and what the server or
// the network said.
type sendError struct {
	words string
	err   error
}

func (e sendError) Unwrap() error { return e.err }
func (e sendError) Error() string {
	if e.words == "" {
		return e.err.Error()
	}
	return e.words + " (" + e.err.Error() + ")"
}

// Sent says whether err came from sending, not from the settings.
func Sent(err error) bool { return errors.As(err, &sendError{}) }

func (m *Mailer) explain(err error) string {
	var said *textproto.Error
	var dns *net.DNSError
	var op *net.OpError
	switch {
	case errors.As(err, &said):
		switch text := err.Error(); {
		case strings.HasPrefix(text, "login: "):
			return "the mail server refuses the login: check the login and the password"
		case strings.HasPrefix(text, "sender: "):
			return "the mail server does not let this login send from " + m.from.Address
		case strings.HasPrefix(text, "recipient: "):
			return "the mail server does not take mail for this address"
		}
		return "the mail server refuses the mail"
	case errors.As(err, &dns):
		return "there is no mail server " + m.host
	case errors.As(err, &op) && op.Op == "dial", errors.Is(err, context.DeadlineExceeded):
		return "the mail server cannot be reached: check the address and the port; some hosting companies block 25, 465 or 587"
	}
	return ""
}

// FileFor is where the page's settings are: next to the accounts file.
func FileFor(accounts string) string { return filepath.Join(filepath.Dir(accounts), "mail.json") }
