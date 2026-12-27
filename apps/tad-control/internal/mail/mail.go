// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

// Package mail sends an e-mail about every message a caller leaves, with
// the recording, through somebody's mail server (SMTP submission).
//
// The messages themselves say what is to do (package voicemail): one
// without its mark has not been mailed. So nothing is lost while the mail
// server or the control plane is away.
package mail

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	netmail "net/mail"
	"net/smtp"
	"net/textproto"
	"regexp"
	"strings"
	"sync"
	"time"

	"littletad/tad-control/internal/voicemail"
)

const (
	pollEvery   = 5 * time.Second
	firstRetry  = time.Minute
	lastRetry   = time.Hour
	sendTimeout = 2 * time.Minute
	// Mail servers take 10 to 25 MB, and base64 adds a third. That is some
	// seven minutes; a longer recording is on the page only.
	maxAudio = 7 << 20
)

// Config is the mail server and who gets the mail.
type Config struct {
	Server   string `json:"server"`             // host:port
	User     string `json:"user"`               // empty: no login
	Password string `json:"password,omitempty"` // likewise
	Plain    bool   `json:"-"`                  // no TLS: a server in one's own network
	From     string `json:"from"`
	To       string `json:"to"`   // "a@x, b@x, sales=c@x": mailbox sales has its own
	Page     string `json:"page"` // the page's address, for a link; may be empty
	Zone     string `json:"zone"` // of the times in the mail; empty: the system's
}

// Mailer sends the mail. A nil Mailer does nothing.
type Mailer struct {
	cfg    Config
	host   string
	direct bool // TLS from the start (465), not STARTTLS
	from   *netmail.Address
	to     []string            // for mailboxes without their own
	own    map[string][]string // by mailbox
	store  *voicemail.Store
	caller func(voicemail.Message) string
	tls    *tls.Config
	zone   *time.Location

	since   time.Time
	tries   map[string]*try // messages not mailed yet, by key
	mailed  map[string]bool // mailed, but the mark could not be written
	down    *try            // the server cannot be used at all
	mu      sync.Mutex
	problem string
}

type try struct {
	next time.Time
	wait time.Duration
}

func (t *try) later(now time.Time) *try {
	if t == nil {
		t = &try{wait: firstRetry}
	} else {
		t.wait = min(2*t.wait, lastRetry)
	}
	t.next = now.Add(t.wait)
	return t
}

// serverError is one that every mail would run into: no connection, no
// TLS, a wrong password.
type serverError struct{ error }

func (e serverError) Unwrap() error { return e.error }

var ownBox = regexp.MustCompile(`^([A-Za-z0-9_-]{1,31})=(.+)$`)

// New checks the configuration; it connects to nothing. caller says in
// words who left a message.
func New(cfg Config, store *voicemail.Store, caller func(voicemail.Message) string) (*Mailer, error) {
	host, port, err := net.SplitHostPort(cfg.Server)
	if err != nil || host == "" || port == "" {
		return nil, fmt.Errorf("mail server %q: host:port", cfg.Server)
	}
	if cfg.Plain && cfg.Password != "" {
		return nil, errors.New("a password needs TLS")
	}
	if (cfg.User == "") != (cfg.Password == "") {
		return nil, errors.New("user and password: both or none")
	}
	m := &Mailer{cfg: cfg, host: host, direct: port == "465" && !cfg.Plain, store: store, caller: caller,
		tls: &tls.Config{ServerName: host}, zone: time.Local, own: map[string][]string{},
		tries: map[string]*try{}, mailed: map[string]bool{}}
	if cfg.Zone != "" {
		if m.zone, err = time.LoadLocation(cfg.Zone); err != nil {
			return nil, fmt.Errorf("time zone %q: as Europe/Berlin", cfg.Zone)
		}
	}
	if m.from, err = netmail.ParseAddress(cfg.From); err != nil {
		return nil, fmt.Errorf("sender %q: not an address", cfg.From)
	}
	if m.from.Name == "" {
		m.from.Name = "LittleTAD"
	}
	for _, s := range strings.Split(cfg.To, ",") {
		if s = strings.TrimSpace(s); s == "" {
			continue
		}
		box := ""
		if p := ownBox.FindStringSubmatch(s); p != nil {
			box, s = p[1], p[2]
		}
		a, err := netmail.ParseAddress(s)
		if err != nil {
			return nil, fmt.Errorf("recipient %q: not an address", s)
		}
		if box == "" {
			m.to = append(m.to, a.Address)
		} else {
			m.own[box] = append(m.own[box], a.Address)
		}
	}
	if len(m.to)+len(m.own) == 0 {
		return nil, errors.New("nobody to send to")
	}
	return m, nil
}

// Problem is why mail is not getting out, "" if it is.
func (m *Mailer) Problem() string {
	if m == nil {
		return ""
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.problem
}

func (m *Mailer) setProblem(s string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.problem = s
}

// Run mails messages until ctx ends: those left since mail was first
// turned on, so that turning it on does not send the old ones.
func (m *Mailer) Run(ctx context.Context) {
	since, err := m.store.MailSince(time.Now())
	if err != nil {
		slog.Error("mail: cannot remember when it was turned on; after a restart, messages left meanwhile are not mailed", "err", err)
	}
	m.since = since
	t := time.NewTicker(pollEvery)
	defer t.Stop()
	for {
		m.pass(ctx, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func key(v voicemail.Message) string { return v.Node + "/" + v.Mailbox + "/" + v.ID }

// pass mails what is due, the oldest first.
func (m *Mailer) pass(ctx context.Context, now time.Time) {
	if m.down != nil && now.Before(m.down.next) {
		return
	}
	list := m.store.List()
	there := map[string]bool{}
	waiting := false
	for i := len(list) - 1; i >= 0; i-- {
		v := list[i]
		k := key(v)
		there[k] = true
		to := m.recipients(v.Mailbox)
		if v.Mailed || m.mailed[k] || v.Time().Before(m.since) || len(to) == 0 {
			continue
		}
		t := m.tries[k]
		if t != nil && now.Before(t.next) {
			waiting = true
			continue
		}
		if ctx.Err() != nil {
			return
		}
		body, err := m.compose(v, to)
		if errors.Is(err, fs.ErrNotExist) {
			continue // deleted meanwhile
		}
		if err == nil {
			err = m.send(ctx, to, body)
		}
		if err == nil {
			delete(m.tries, k)
			m.down = nil
			slog.Info("message mailed", "node", v.Node, "mailbox", v.Mailbox, "message", v.ID)
			if err := m.store.SetMailed(v.Node, v.Mailbox, v.ID); err != nil && !errors.Is(err, fs.ErrNotExist) {
				m.mailed[k] = true
				slog.Error("mail: a message may be mailed again after a restart", "message", v.ID, "err", err)
			}
			continue
		}
		if ctx.Err() != nil {
			return
		}
		waiting = true
		m.setProblem(err.Error())
		if errors.As(err, &serverError{}) {
			m.down = m.down.later(now)
			slog.Warn("messages not mailed", "err", err, "again_in", m.down.wait.String())
			return
		}
		m.down = nil
		t = t.later(now)
		m.tries[k] = t
		slog.Warn("message not mailed", "message", v.ID, "err", err, "again_in", t.wait.String())
	}
	if !waiting {
		m.down = nil
		m.setProblem("")
	}
	for k := range m.tries {
		if !there[k] {
			delete(m.tries, k)
		}
	}
	for k := range m.mailed {
		if !there[k] {
			delete(m.mailed, k)
		}
	}
}

func (m *Mailer) recipients(mailbox string) []string {
	if to := m.own[mailbox]; to != nil {
		return to
	}
	return m.to
}

// Test sends a mail without a message to everybody who may get one.
func (m *Mailer) Test(ctx context.Context) error {
	seen := map[string]bool{}
	var all []string
	lists := [][]string{m.to}
	for _, l := range m.own {
		lists = append(lists, l)
	}
	for _, l := range lists {
		for _, a := range l {
			if !seen[a] {
				seen[a] = true
				all = append(all, a)
			}
		}
	}
	now := time.Now()
	b, err := m.build(all, fmt.Sprintf("test-%d", now.UnixNano()), now, "LittleTAD can send mail",
		"This is a test. Messages callers leave will come like this, with the recording.\n", nil, "")
	if err != nil {
		return err
	}
	return m.send(ctx, all, b)
}

// compose makes the mail about v.
func (m *Mailer) compose(v voicemail.Message, to []string) ([]byte, error) {
	f, err := m.store.Audio(v.Node, v.Mailbox, v.ID)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	audio, err := io.ReadAll(io.LimitReader(f, maxAudio+1))
	if err != nil {
		return nil, err
	}
	who, at := oneLine(m.caller(v)), v.Time().In(m.zone)
	s := int(v.Duration().Round(time.Second).Seconds())
	length := fmt.Sprintf("%d:%02d", s/60, s%60)

	var t strings.Builder
	fmt.Fprintf(&t, "From:     %s\n", who)
	if v.Called != "" {
		fmt.Fprintf(&t, "Called:   %s\n", oneLine(v.Called))
	}
	fmt.Fprintf(&t, "Left:     %s\nLength:   %s\nMailbox:  %s\n", at.Format("Mon, 2 Jan 2006, 15:04 MST"), length, v.Mailbox)
	if len(audio) > maxAudio {
		t.WriteString("\nThe recording is too long for a mail.\n")
		audio = nil
	}
	if m.cfg.Page != "" {
		fmt.Fprintf(&t, "\n%s/#messages\n", strings.TrimRight(m.cfg.Page, "/"))
	}
	return m.build(to, v.ID, time.Now(), "Message from "+who+", "+length, t.String(),
		audio, "message-"+at.Format("20060102-150405")+".wav")
}

// oneLine is text a caller may have made up, for one line of a mail.
func oneLine(s string) string {
	s = strings.Join(strings.FieldsFunc(s, func(r rune) bool { return r < ' ' || r == 0x7f }), " ")
	return strings.ToValidUTF8(s, "?")
}

func (m *Mailer) build(to []string, id string, date time.Time, subject, text string, audio []byte, name string) ([]byte, error) {
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	domain := m.from.Address[strings.LastIndex(m.from.Address, "@")+1:]
	for _, h := range [][2]string{
		{"From", m.from.String()},
		{"To", strings.Join(to, ", ")},
		{"Subject", mime.QEncoding.Encode("utf-8", subject)},
		{"Date", date.Format(time.RFC1123Z)},
		{"Message-ID", "<" + id + "@" + domain + ">"}, // the same when it is sent again
		{"Auto-Submitted", "auto-generated"},
		{"MIME-Version", "1.0"},
		{"Content-Type", `multipart/mixed; boundary="` + w.Boundary() + `"`},
	} {
		fmt.Fprintf(&b, "%s: %s\r\n", h[0], h[1])
	}
	b.WriteString("\r\n")
	p, err := w.CreatePart(textproto.MIMEHeader{
		"Content-Type": {"text/plain; charset=utf-8"}, "Content-Transfer-Encoding": {"quoted-printable"}})
	if err != nil {
		return nil, err
	}
	q := quotedprintable.NewWriter(p)
	io.WriteString(q, strings.ReplaceAll(text, "\n", "\r\n"))
	if err := q.Close(); err != nil {
		return nil, err
	}
	if audio != nil {
		p, err := w.CreatePart(textproto.MIMEHeader{
			"Content-Type": {"audio/wav"}, "Content-Transfer-Encoding": {"base64"},
			"Content-Disposition": {`attachment; filename="` + name + `"`}})
		if err != nil {
			return nil, err
		}
		e := base64.StdEncoding.EncodeToString(audio)
		for len(e) > 76 {
			io.WriteString(p, e[:76]+"\r\n")
			e = e[76:]
		}
		io.WriteString(p, e+"\r\n")
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// send hands a mail to the server.
func (m *Mailer) send(ctx context.Context, to []string, body []byte) error {
	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	d := net.Dialer{Timeout: 20 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", m.cfg.Server)
	if err != nil {
		return serverError{err}
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() }) // also when we are to stop
	defer stop()
	if m.direct {
		conn = tls.Client(conn, m.tls)
	}
	c, err := smtp.NewClient(conn, m.host)
	if err != nil {
		return serverError{err}
	}
	defer c.Close()
	if !m.direct && !m.cfg.Plain {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return serverError{errors.New("the mail server offers no TLS")}
		}
		if err := c.StartTLS(m.tls); err != nil {
			return serverError{err}
		}
	}
	if m.cfg.User != "" {
		if err := c.Auth(smtp.PlainAuth("", m.cfg.User, m.cfg.Password, m.host)); err != nil {
			return serverError{fmt.Errorf("login: %w", err)}
		}
	}
	if err := c.Mail(m.from.Address); err != nil {
		return fmt.Errorf("sender: %w", err)
	}
	var refused error
	taken := 0
	for _, a := range to {
		if err := c.Rcpt(a); err != nil {
			refused = fmt.Errorf("recipient: %w", err)
			slog.Warn("mail: the server refuses a recipient", "err", err)
			continue
		}
		taken++
	}
	if taken == 0 {
		return refused
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(body); err != nil {
		return err
	}
	if err := w.Close(); err != nil { // now it is theirs
		return err
	}
	c.Quit()
	return nil
}
