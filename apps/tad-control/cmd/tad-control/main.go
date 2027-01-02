// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

// Command control is the prototype control plane: media nodes connect to
// it over WebSocket (docs/protocol.md), and it sends them their accounts
// with the scenario of each (internal/config); the nodes run the calls and
// report them. A status page lists the conference rooms with their
// members, the nodes with their load, accounts (registration state) and
// calls with the block each is in, and the recently ended calls;
// /api/status has the same as JSON.
//
//	control -listen :8080 -accounts accounts.json -recordings DIR
//
// DIR is where the nodes record, each in DIR/<node id> (its
// TAD_RECORDINGS_DIR); the page then lists the messages callers left.
//
// The page refreshes itself from /?part=1 and has buttons for the
// conference controls, which POST to:
//
//	/api/call/mute?node=ID&call=ID&muted=true|false
//	/api/call/hangup?node=ID&call=ID
//	/api/room/end?node=ID&room=NAME   (hangs up every call in the room)
//	/api/room/invite?node=ID&room=NAME   (form: account, to; calls to and
//	                                   puts whoever answers into the room)
//	/api/drain?node=ID                (no new calls; the node reports when
//	                                   its last call has ended)
//	/api/message/heard?node=ID&mailbox=NAME&id=ID
//	/api/message/delete?node=ID&mailbox=NAME&id=ID
//
// GET /api/message/audio?node=ID&mailbox=NAME&id=ID is the message itself,
// GET /api/messages/export all of them in a zip file (?since=MS: those left
// at that moment or later, Unix time in ms).
//
// POSTs from other sites are refused (Origin / Sec-Fetch-Site); anything
// else about who may use the page is up to a proxy in front (Caddy).
//
// With -sounds DIR, the directory the nodes have as their sounds directory,
// the page lists the sound files the scenarios play, and takes new ones:
//
//	GET  /api/sound?name=greeting.wav          the file, if it is there
//	POST /api/sound?name=greeting.wav          the body (WAV) in its place
//	POST /api/sound/delete?name=greeting.wav
//
// With -speech URL (or TAD_SPEECH_URL), the speech server
// (apps/tad-speech), the page also makes them from text:
//
//	GET  /api/speech       the voices
//	POST /api/speech       {"text", "voice", "pace"}: the speech, as WAV;
//	                       nothing is saved
//
// The page's form for SIP accounts:
//
//	GET  /api/account?node=ID&account=NAME     the account, without its password
//	                                           (no account: a new one), and
//	                                           what the form offers
//	POST /api/account?node=ID&account=NAME     the form, as JSON
//	POST /api/account/delete?node=ID&account=NAME
//
// Conference rooms (with their PINs):
//
//	GET  /api/room?room=ID        a room
//	POST /api/room?room=ID        the room, as JSON (no id: a new one)
//	POST /api/room/delete?room=ID
//	GET  /api/room/invitation?room=ID   the numbers that lead into it, each
//	                              with the text of an invitation
//	POST /api/room/invitation?room=ID   {"number", "to"}: that text by mail
//
// Nodes on other machines, if TAD_NODES_URL says where they connect
// (wss://HOST/v1/node). Of a token only its SHA-256 is kept:
//
//	POST /api/node/add     {"node", "address", "prompts"}: a new one; the
//	                       answer is the files that start it there, with its token
//	POST /api/node/token   the same with another token; the old one is no longer valid
//	POST /api/node/delete?node=ID
//
// Files it edits as they are, checked before they are saved; the nodes get
// them at once (GET, POST):
//
//	/api/scenario?file=menu.json
//	/api/node/config?node=ID
//
// Scenarios nobody answers with yet:
//
//	POST /api/scenario/add                     a ready-made one, or a document
//	POST /api/scenario/delete?file=menu.json
//
// Accounts and scenarios are changed on the page (a node's Config, too) only with
// -page-password (or TAD_PAGE_PASSWORD_SET=1), which says that the proxy asks
// for one.
//
// With TAD_SMTP_SERVER and TAD_MAIL_TO every message is mailed too, with its
// recording (README.md, "Mail"); -mail-test sends a test mail and exits.
// Without them the page sets it up (with -page-password), in mail.json next to
// the accounts file:
//
//	GET  /api/mail         the settings, without the password
//	POST /api/mail         new ones, as JSON; they are used at once
//	POST /api/mail/test    a test mail with those in the body
//	POST /api/mail/off     no more mail; the settings are deleted
//
// With -notification URL (or TAD_NOTIFICATION_URL), apps/tad-notification, the messages also come
// into chats (README.md, "Telegram"). Its settings are with the bot; with
// -page-password the page has them, and hands on what is asked below
//
//	/api/bot/telegram      as /settings/telegram of apps/tad-notification
//
// With -messages-days N (or TAD_MESSAGES_DAYS) messages older than N days are
// deleted, heard or not.
//
// With -new NODE a missing accounts file is made: that node without accounts,
// and an answering machine next to it, so the page can do the rest.
//
// Nodes connect to ws://HOST:8080/v1/node, and those that share no
// directories with it get the sounds and bring their recordings below /v1/node/.
// TAD_CONTROL_TOKENS ("node=token,…") restricts which nodes are accepted; empty accepts any, but none through a proxy.
package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"hash/crc32"
	"html/template"
	"io"
	"io/fs"
	"log"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata" // the image has none; TZ is for the times in mails

	"littletad/tad-control/internal/bot"
	"littletad/tad-control/internal/config"
	"littletad/tad-control/internal/mail"
	"littletad/tad-control/internal/node"
	"littletad/tad-control/internal/proto"
	"littletad/tad-control/internal/sounds"
	"littletad/tad-control/internal/speech"
	"littletad/tad-control/internal/voicemail"
)

// version is set by the build (-ldflags "-X main.version=1.2.3"), from git.
var version = "dev"

func main() {
	listen := flag.String("listen", ":8080", "address to listen on")
	file := flag.String("accounts", "accounts.json", "accounts file, with their scenarios")
	newNode := flag.String("new", "", "if there is no accounts file, make one for this node id, without accounts, and an answering machine next to it")
	heartbeat := flag.Int("heartbeat", 10, "heartbeat interval for nodes, seconds")
	incoming := flag.Int("incoming-timeout", 2000, "ms a node waits for a decision on a new call")
	recordings := flag.String("recordings", "", "directory the nodes record into, each in a directory named by its id (voicemail)")
	soundsDir := flag.String("sounds", "", "directory of your own sound files, the nodes' sounds directory; the page changes them if it can be written")
	speechURL := flag.String("speech", envOr("TAD_SPEECH_URL", ""), "address of the speech server, for sounds from text on the page (default from TAD_SPEECH_URL; none: no such thing)")
	botURL := flag.String("notification", envOr("TAD_NOTIFICATION_URL", ""), "address of tad-notification, whose bot brings messages into chats (default from TAD_NOTIFICATION_URL; none: no such thing)")
	callsFile := flag.String("calls", "", "file to keep the ended calls in (default: none, they are gone after a restart)")
	callsDays := flag.Int("calls-days", 90, "days a call stays in the -calls file; 0: for ever")
	messagesDays := flag.String("messages-days", envOr("TAD_MESSAGES_DAYS", "0"), "days a message is kept, heard or not; 0: until it is deleted by hand (default from TAD_MESSAGES_DAYS)")
	pagePassword := flag.Bool("page-password", isSet(os.Getenv("TAD_PAGE_PASSWORD_SET")), "the proxy in front asks for a password: SIP accounts can be changed on the page (default from TAD_PAGE_PASSWORD_SET)")
	logFormat := flag.String("log-format", envOr("TAD_LOG_FORMAT", "text"), "log lines: text or json (default from TAD_LOG_FORMAT)")
	mailTest := flag.Bool("mail-test", false, "send a test mail with the TAD_SMTP_… and TAD_MAIL_… settings and exit")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println("tad-control", version)
		return
	}
	if err := setupLog(*logFormat); err != nil {
		fmt.Fprintln(os.Stderr, "control:", err)
		os.Exit(2)
	}

	if *mailTest {
		if err := testMail(*file); err != nil {
			fatal("mail", err)
		}
		fmt.Println("the mail server took the test mail")
		return
	}

	if *newNode != "" {
		made, err := config.Create(*file, *newNode)
		if err != nil {
			fatal("new", err)
		}
		if made {
			slog.Info("made an accounts file: add your SIP account on the page", "file", *file)
		}
	}
	store, err := config.Open(*file)
	if err != nil {
		fatal("accounts", err)
	}
	cfg := store.File()
	var messages *voicemail.Store
	if *recordings != "" {
		if messages, err = voicemail.Open(*recordings); err != nil {
			fatal("recordings", err)
		}
	}

	var ownSounds *sounds.Store
	if *soundsDir != "" {
		if ownSounds, err = sounds.Open(*soundsDir); err != nil {
			fatal("sounds", err)
		}
	}

	speaker, err := speech.New(*speechURL)
	if err != nil {
		fatal("speech", err)
	}

	keepDays, err := parseDays(*messagesDays)
	if err == nil && keepDays > 0 && messages == nil {
		err = errors.New("needs -recordings")
	}
	if err != nil {
		fatal("messages-days", err)
	}
	if keepDays > 0 {
		expire(messages, keepDays)
		go func() {
			for range time.Tick(time.Hour) {
				expire(messages, keepDays)
			}
		}()
	}

	nodesAt := os.Getenv("TAD_NODES_URL")
	if err := nodesURL(nodesAt); err != nil {
		fatal("TAD_NODES_URL", err)
	}
	envTokens := parseTokens(os.Getenv("TAD_CONTROL_TOKENS"))

	env, err := mailEnv()
	if err == nil && env.Server != "" && messages == nil {
		err = errors.New("needs -recordings")
	}
	var mailing *mail.Service
	if err == nil && messages != nil {
		mailing, err = mail.Open(mail.FileFor(*file), env, messages, callerName)
	}
	if err != nil {
		fatal("mail", err)
	}

	var calls *node.CallLog
	if *callsFile != "" {
		if *callsDays < 0 {
			fatal("calls-days", errors.New("must not be negative"))
		}
		if calls, err = node.OpenCallLog(*callsFile, time.Duration(*callsDays)*24*time.Hour); err != nil {
			fatal("calls", err)
		}
		// also when nobody calls for days
		go func() {
			for range time.Tick(24 * time.Hour) {
				if err := calls.Trim(); err != nil {
					slog.Error("call log: old calls stay", "err", err)
				}
			}
		}()
	}

	reg := node.NewRegistry(node.Config{
		Calls:      calls,
		HeartbeatS: *heartbeat,
		Tokens:     envTokens,
		TokenSums:  func() map[string]string { return store.File().TokenSums() },
		Nodes:      func() []string { return store.File().NodeIDs() },
		Sounds:     ownSounds.Manifest,
		Mailboxes:  messages.Counts,
		ConfigureFor: func(id string) proto.Configure {
			accounts, dialAllow, dtmf := store.File().For(id)
			return proto.Configure{
				Accounts:          accounts,
				DTMFMethods:       dtmf,
				DialAllow:         dialAllow,
				IncomingTimeoutMS: *incoming,
				Fallback:          &proto.Fallback{Action: "scenario"},
				Rooms:             store.Rooms(),
			}
		},
	})

	chats, err := bot.New(*botURL, bot.Source{Messages: messages, Caller: callerName,
		Mailboxes: func() []string { return store.File().Mailboxes() }, Health: func() bot.Health { return health(reg.Snapshot()) },
		Page: os.Getenv("TAD_PAGE_URL")})
	if err != nil {
		fatal("notification", err)
	}
	working, stopWorking := context.WithCancel(context.Background())
	defer stopWorking()
	go chats.Run(working)

	// why SIP accounts cannot be changed on the page
	mayEdit := func() error {
		if !*pagePassword {
			return errNoPassword
		}
		return store.Writable()
	}
	mayScenario := func() error {
		if !*pagePassword {
			return errScenarioNoPassword
		}
		return store.ScenariosWritable()
	}
	current := func() status {
		s := newStatus(reg, messages)
		s.MailProblem, s.MailTo = mailing.Problem(), mailing.To()
		s.Bot, s.Chats, s.BotProblem = chats != nil, chats.Services(), chats.Problem()
		s.MessagesDays = keepDays
		files := store.ScenarioFiles()
		s.addSounds(ownSounds, store.File().Sounds(files))
		s.Speech = speaker != nil
		s.addScenarios(files, ownSounds)
		s.addRooms(store.File())
		if err := mayScenario(); err != nil {
			s.ScenariosReadOnly = strings.TrimPrefix(err.Error(), "read-only: ")
		}
		s.NodesElsewhere, s.PageNodes = nodesAt != "", pageNodes(store.File())
		if err := mayEdit(); err != nil {
			s.AccountsReadOnly = strings.TrimPrefix(err.Error(), "read-only: ")
		}
		return s
	}
	// a node without our directories hears of a change in them soon after it,
	// whoever made it
	go func() {
		for range time.Tick(filesEvery) {
			reg.SyncFiles(context.Background())
		}
	}()

	receive := messages.Receive
	if messages == nil { // the node keeps them, and says why
		receive = func(string, string, int64, io.Reader) error {
			return errors.New("the control plane has no directory for recordings (-recordings)")
		}
	}
	nodes := http.NewServeMux()
	nodes.Handle("/v1/node", reg)
	nodes.Handle(node.FilesPath, reg.Files(ownSounds.Audio, receive))
	mux := http.NewServeMux()
	mux.Handle("/v1/node", nodes)
	mux.Handle(node.FilesPath, nodes)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		name := "page"
		if r.URL.Query().Get("part") != "" {
			name = "content"
		}
		if err := statusPage.ExecuteTemplate(w, name, current()); err != nil {
			slog.Error("status page", "err", err)
		}
	})
	mux.HandleFunc("/api/status", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		enc.Encode(current())
	})
	mux.HandleFunc("/api/drain", action(reg, func(n *node.Node, r *http.Request) (string, error) {
		if err := n.Drain(r.Context()); err != nil {
			return "", err
		}
		return "draining", nil
	}))
	mux.HandleFunc("/api/call/mute", action(reg, func(n *node.Node, r *http.Request) (string, error) {
		c, err := callOf(n, r)
		if err != nil {
			return "", err
		}
		muted, err := strconv.ParseBool(r.URL.Query().Get("muted"))
		if err != nil {
			return "", errBadRequest("muted: true or false")
		}
		if err := c.Mute(muted); err != nil {
			return "", err
		}
		if muted {
			return "muted", nil
		}
		return "unmuted", nil
	}))
	mux.HandleFunc("/api/call/hangup", action(reg, func(n *node.Node, r *http.Request) (string, error) {
		c, err := callOf(n, r)
		if err != nil {
			return "", err
		}
		if err := c.Hangup(0); err != nil {
			return "", err
		}
		return "hung up", nil
	}))
	mux.HandleFunc("/api/room/end", action(reg, func(n *node.Node, r *http.Request) (string, error) {
		room := r.URL.Query().Get("room")
		if room == "" {
			return "", errBadRequest("room required")
		}
		done, err := n.EndRoom(room)
		if err != nil {
			return "", err
		}
		if done == 0 {
			return "", errNotFound("no calls in room " + room)
		}
		return fmt.Sprintf("hung up %d call(s)", done), nil
	}))
	mux.HandleFunc("/api/room/invite", action(reg, invite))
	mux.HandleFunc("/api/scenario/add", scenario(mayScenario, func(w http.ResponseWriter, r *http.Request) (string, error) {
		var n config.NewScenario
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxEdit))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&n); err != nil {
			return "", err
		}
		file, room, err := store.AddScenario(n)
		if err != nil {
			return "", err
		}
		done := "added as " + file
		if room != nil {
			if _, err := apply(r.Context(), reg, room, ""); err != nil {
				return "", err
			}
			done += ", with a room"
		}
		return done + "; choose it in an account", nil
	}))
	mux.HandleFunc("/api/scenario/delete", scenario(mayScenario, func(w http.ResponseWriter, r *http.Request) (string, error) {
		return "deleted", store.DeleteScenario(r.URL.Query().Get("file"))
	}))
	mux.HandleFunc("/api/scenario", editor(reg, mayScenario,
		func(r *http.Request) ([]byte, error, error) { return store.Scenario(r.URL.Query().Get("file")) },
		func(r *http.Request, b []byte) (*config.Change, string, error) {
			c, err := store.SetScenario(r.URL.Query().Get("file"), b)
			return c, "", err
		}))
	mux.HandleFunc("/api/room", room(reg, store, mayEdit))
	mux.HandleFunc("/api/room/delete", deleteRoom(reg, store, mayEdit))
	mux.HandleFunc("/api/account", account(reg, store, mayEdit))
	mux.HandleFunc("/api/account/delete", deleteAccount(reg, store, mayEdit))
	mux.HandleFunc("/api/node/config", editor(reg, mayEdit,
		func(r *http.Request) ([]byte, error, error) { return store.Node(r.URL.Query().Get("node")) },
		func(r *http.Request, b []byte) (*config.Change, string, error) {
			id := r.URL.Query().Get("node")
			c, err := store.SetNode(id, b)
			return c, id, err
		}))
	mux.HandleFunc("/api/node/add", setUpNode(reg, store, nodesAt, envTokens, false, mayEdit))
	mux.HandleFunc("/api/node/token", setUpNode(reg, store, nodesAt, envTokens, true, mayEdit))
	mux.HandleFunc("/api/node/delete", deleteNode(reg, store, mayEdit))
	mux.HandleFunc("/api/message/audio", audio(messages))
	mux.HandleFunc("/api/room/recording/audio", audio(messages.Rooms()))
	mux.HandleFunc("/api/room/recording/delete", message(messages.Rooms().Delete, "deleted"))
	mux.HandleFunc("/api/room/recordings/export", export(messages.Rooms(), "rooms"))
	mux.HandleFunc("/api/messages/export", export(messages, "messages"))
	mux.HandleFunc("/api/message/heard", message(messages.SetHeard, "heard"))
	mux.HandleFunc("/api/message/delete", message(messages.Delete, "deleted"))
	mayMail := func() error {
		if !*pagePassword {
			return errMailNoPassword
		}
		return nil
	}
	mux.HandleFunc("/api/room/invitation", invitation(store, mailing, mayMail))
	mux.HandleFunc("/api/mail", mailSettings(mailing, mayMail))
	mux.HandleFunc("/api/mail/test", mailAction(mailing, mayMail, "the mail server took the test mail: look into your inbox, and into spam",
		func(r *http.Request, c mail.Config) error { return mailing.Test(r.Context(), c) }))
	mux.HandleFunc("/api/mail/off", mailAction(mailing, mayMail, "mail is off, and its settings are deleted",
		func(*http.Request, mail.Config) error { return mailing.Off() }))
	mux.HandleFunc("/api/bot/{path...}", botSettings(chats, *pagePassword))
	mux.HandleFunc("/api/sound", sound(ownSounds))
	mux.HandleFunc("/api/sound/delete", deleteSound(ownSounds))
	mux.HandleFunc("/api/speech", speak(speaker))
	mux.HandleFunc("/favicon.svg", icon("image/svg+xml", []byte(markSVG)))
	mux.HandleFunc("/favicon.ico", icon("image/png", markPNG)) // asked for by browsers that take no SVG
	mux.HandleFunc("/apple-touch-icon.png", icon("image/png", markPNG))
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("ok\n"))
	})

	srv := &http.Server{Addr: *listen, Handler: nodesOnly(nodes, mux), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		slog.Info("listening", "version", version, "addr", *listen, "nodes", len(cfg.Nodes))
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			fatal("listen", err)
		}
	}()

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	<-sig
	stopping, done := context.WithTimeout(context.Background(), 5*time.Second)
	defer done()
	srv.Shutdown(stopping)
	mailing.Close()
}

const filesEvery = 5 * time.Second

// nodesOnly: what the proxy lets through without the page's password, for the
// nodes, it marks with this header (deploy/all-in-one/caddy.sh), and then there
// is no page, however the path is written.
func nodesOnly(nodes, all http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Tad-Nodes-Only") != "" {
			nodes.ServeHTTP(w, r)
			return
		}
		all.ServeHTTP(w, r)
	})
}

// mailEnv is the mail as the environment sets it: a password on the command
// line is in every list of processes. Without TAD_SMTP_SERVER the page sets it.
func mailEnv() (mail.Config, error) {
	c := mail.Config{
		Server: os.Getenv("TAD_SMTP_SERVER"),
		User:   os.Getenv("TAD_SMTP_USER"), Password: os.Getenv("TAD_SMTP_PASSWORD"),
		From: os.Getenv("TAD_MAIL_FROM"), To: os.Getenv("TAD_MAIL_TO"),
		Page: os.Getenv("TAD_PAGE_URL"), Zone: os.Getenv("TZ"),
	}
	switch v := envOr("TAD_SMTP_TLS", "on"); v {
	case "on":
	case "off":
		c.Plain = true
	default:
		return c, fmt.Errorf("TAD_SMTP_TLS=%s: on or off", v)
	}
	return c, nil
}

func callerName(m voicemail.Message) string { return callerOf(m).String() }

// testMail sends a test mail with the settings that apply.
func testMail(accounts string) error {
	env, err := mailEnv()
	if err != nil {
		return err
	}
	file := mail.FileFor(accounts)
	cfg, _, err := mail.Load(file, env)
	if err != nil {
		return err
	}
	if cfg.Server == "" {
		return fmt.Errorf("mail is off: TAD_SMTP_SERVER is not set, and there is no %s", file)
	}
	m, err := mail.New(cfg, nil, callerName)
	if err != nil {
		return err
	}
	return m.Test(context.Background())
}

// maxDays is a hundred years: more is a typing error.
const maxDays = 36500

func parseDays(s string) (int, error) {
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 || n > maxDays {
		return 0, fmt.Errorf("%q: a number of days, 0 to %d", s, maxDays)
	}
	return n, nil
}

// expire deletes the messages and the recordings of rooms older than days.
func expire(store *voicemail.Store, days int) {
	expireIn(store, days)
	expireIn(store.Rooms(), days)
}

func expireIn(store *voicemail.Store, days int) {
	gone, err := store.Expire(time.Now(), days)
	for _, m := range gone {
		slog.Info("message deleted, too old", "node", m.Node, "mailbox", m.Mailbox, "message", m.ID, "heard", m.Heard, "days", days)
	}
	if err != nil {
		slog.Error("old messages stay", "err", err)
	}
}

// status is what the page shows and /api/status returns.
type status struct {
	node.Snapshot
	Version     string // of the control plane
	Voicemail   bool   // the control plane has the recordings
	Messages    []voicemail.Message
	NewMessages int
	// messages are deleted after so many days; 0: they are not
	MessagesDays int
	MailTo       string `json:",omitempty"` // who gets them by mail; "": nobody
	MailProblem  string `json:",omitempty"` // why messages are not mailed
	// the bot, by messaging service: who gets the messages there
	Bot        bool
	Chats      map[string]bot.Summary `json:",omitempty"`
	BotProblem string                 `json:",omitempty"` // there is one, and it is not there
	// the owner's sound files and those the scenarios play
	SoundFiles     bool // the control plane has the nodes' sounds directory
	Sounds         []sounds.Sound
	SoundsReadOnly string `json:",omitempty"` // why they cannot be changed here
	Speech         bool   // there is a speech server
	// why SIP accounts cannot be changed here
	AccountsReadOnly string `json:",omitempty"`
	// nodes on other machines can connect
	NodesElsewhere bool
	// the nodes added on the page, which can be deleted on it, too
	PageNodes map[string]*pageNode `json:"-"`
	// what there is to answer with
	Scenarios         []scenarioView
	ScenariosReadOnly string `json:",omitempty"`
	// the rooms callers find by PIN, and the numbers that ask for one
	ConferenceRooms []roomView
	// what was recorded in them; the Mailbox is the id of the room
	RoomRecordings []voicemail.Message
}

// roomView is a room that is set up, with who is in it now. /api/status, which
// others may read out, has no PINs.
type roomView struct {
	ID        string `json:"room"`
	Title     string `json:"name"`
	PIN       string `json:"-"`
	ListenPIN string `json:"-"`
	HostPIN   string `json:"-"`
	Waits     bool   `json:"wait_for_host,omitempty"`
	Ends      bool   `json:"ends_after_host,omitempty"`
	Record    bool   `json:"record,omitempty"`
	Max       int    `json:"max_participants,omitempty"`
	In        int    `json:"participants"`
	// a room is on one node: with two here, these are two conversations
	Nodes []roomNode `json:"nodes,omitempty"`
}

// roomNode is a room on one node: the numbers there that lead into it, and
// who is in it.
type roomNode struct {
	Node    string   `json:"node"`
	Numbers []string `json:"numbers,omitempty"`
	In      int      `json:"participants"`
}

// on is the part of the room on a node, added if it is not there yet.
func (v *roomView) on(node string) *roomNode {
	i := slices.IndexFunc(v.Nodes, func(n roomNode) bool { return n.Node == node })
	if i < 0 {
		i = len(v.Nodes)
		v.Nodes = append(v.Nodes, roomNode{Node: node})
	}
	return &v.Nodes[i]
}

// RoomNumber is whether any number leads into a room that is set up.
func (s status) RoomNumber() bool {
	return slices.ContainsFunc(s.ConferenceRooms, func(r roomView) bool {
		return slices.ContainsFunc(r.Nodes, func(n roomNode) bool { return len(n.Numbers) > 0 })
	})
}

func (s *status) addRooms(f *config.File) {
	for _, r := range f.Rooms {
		v := roomView{ID: r.Room, Title: r.Title(), PIN: r.PIN, ListenPIN: r.ListenPIN, Max: r.Max,
			HostPIN: r.HostPIN, Waits: r.WaitForHost, Ends: r.EndAfterHost != nil, Record: r.Record}
		for _, w := range f.Ways(r.Room) {
			n := v.on(w.Node)
			n.Numbers = append(n.Numbers, config.Spaced(w.Number))
		}
		for _, live := range s.Rooms {
			if live.Name == r.Room {
				v.In += len(live.Members)
				v.on(live.Node).In = len(live.Members)
			}
		}
		sort.Slice(v.Nodes, func(i, j int) bool { return v.Nodes[i].Node < v.Nodes[j].Node })
		s.ConferenceRooms = append(s.ConferenceRooms, v)
	}
	sort.SliceStable(s.ConferenceRooms, func(i, j int) bool {
		return strings.ToLower(s.ConferenceRooms[i].Title) < strings.ToLower(s.ConferenceRooms[j].Title)
	})
}

// RoomTitle is the name of a room by its id, or the id if it has none.
func (s status) RoomTitle(id string) string {
	for _, r := range s.ConferenceRooms {
		if r.ID == id {
			return r.Title
		}
	}
	return id
}

type scenarioView struct {
	config.ScenarioFile
	Steps  []node.FlowStep `json:"steps"`
	Silent []string        `json:"unknown_sounds,omitempty"` // it plays, and nobody may have
}

func (s *status) addScenarios(files []config.ScenarioFile, own *sounds.Store) {
	for _, f := range files {
		s.Scenarios = append(s.Scenarios, scenarioView{f, node.Steps(f.Doc), own.Unknown(f.Sounds())})
	}
}

func (s *status) addSounds(store *sounds.Store, uses map[string][]string) {
	if store == nil {
		return
	}
	s.SoundFiles, s.Sounds = true, store.List(uses)
	if err := store.ReadOnly(); err != nil {
		s.SoundsReadOnly = strings.TrimPrefix(err.Error(), "read-only: ")
	}
}

func newStatus(reg *node.Registry, store *voicemail.Store) status {
	s := status{Snapshot: reg.Snapshot(), Version: version, Voicemail: store != nil, Messages: store.List(), RoomRecordings: store.Rooms().List()}
	for _, m := range s.Messages {
		if !m.Heard {
			s.NewMessages++
		}
	}
	return s
}

// leaves says when a message will be deleted, in the last week before.
func leaves(m voicemail.Message, days int) string {
	if days == 0 {
		return ""
	}
	at := m.Expires(days)
	left := time.Until(at)
	switch n := int(left / (24 * time.Hour)); {
	case at.IsZero() || n >= 7:
		return ""
	case left < 24*time.Hour:
		return "deleted within a day"
	case n == 1:
		return "deleted in 1 day"
	default:
		return fmt.Sprintf("deleted in %d days", n)
	}
}

// audio serves the recording of a message; with ranges, which browsers
// need to seek (and Safari to play at all).
func audio(store *voicemail.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "GET only", http.StatusMethodNotAllowed)
			return
		}
		q := r.URL.Query()
		f, err := store.Audio(q.Get("node"), q.Get("mailbox"), q.Get("id"))
		if err != nil {
			messageError(w, err)
			return
		}
		defer f.Close()
		w.Header().Set("Content-Type", "audio/wav")
		w.Header().Set("Cache-Control", "no-store")
		http.ServeContent(w, r, "", time.Time{}, f)
	}
}

// sound serves one of the owner's sound files (GET) or puts the body in its
// place (POST). The nodes that share the directory need not be told: they
// open it for every call.
func sound(store *sounds.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name := r.URL.Query().Get("name")
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			f, err := store.Audio(name)
			if err != nil {
				soundError(w, err)
				return
			}
			defer f.Close()
			w.Header().Set("Content-Type", "audio/wav")
			w.Header().Set("Cache-Control", "no-store")
			http.ServeContent(w, r, "", time.Time{}, f)
			return
		}
		if !mayPost(w, r) {
			return
		}
		b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, sounds.MaxBytes))
		if err != nil {
			http.Error(w, fmt.Sprintf("the file is too big: %d minutes at most", sounds.MaxDuration/time.Minute), http.StatusRequestEntityTooLarge)
			return
		}
		if err := store.Save(name, b); err != nil {
			soundError(w, err)
			return
		}
		slog.Info("sound saved", "file", name, "bytes", len(b))
		w.Write([]byte("saved; the next call plays it\n"))
	}
}

func deleteSound(store *sounds.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !mayPost(w, r) {
			return
		}
		name := r.URL.Query().Get("name")
		if err := store.Delete(name); err != nil {
			soundError(w, err)
			return
		}
		slog.Info("sound deleted", "file", name)
		w.Write([]byte("deleted\n"))
	}
}

// speak lists the voices (GET) or has the text in the body spoken (POST).
// The page turns the answer into a sound file and saves it as any other.
func speak(c *speech.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if c == nil {
			http.Error(w, "there is no speech server (-speech)", http.StatusNotFound)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.Method == http.MethodGet {
			voices, err := c.Voices(r.Context())
			if err != nil {
				speechError(w, r, err)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(struct {
				Voices  []speech.Voice `json:"voices"`
				MaxText int            `json:"max_text"`
			}{voices, speech.MaxText})
			return
		}
		if !mayPost(w, r) {
			return
		}
		var t speech.Text
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxEdit))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&t); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		wav, err := c.Speak(r.Context(), t)
		if err != nil {
			speechError(w, r, err)
			return
		}
		w.Header().Set("Content-Type", "audio/wav")
		w.Write(wav)
	}
}

func speechError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case r.Context().Err() != nil: // nobody waits for it any more
	case errors.Is(err, speech.ErrInvalid):
		http.Error(w, strings.TrimPrefix(err.Error(), speech.ErrInvalid.Error()+": "), http.StatusBadRequest)
	default:
		slog.Error("speech", "err", err)
		http.Error(w, "the speech server does not answer; see the log", http.StatusBadGateway)
	}
}

func soundError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		http.Error(w, "no such sound", http.StatusNotFound)
	case errors.Is(err, sounds.ErrInvalid):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.Is(err, sounds.ErrReadOnly):
		http.Error(w, err.Error(), http.StatusConflict)
	default:
		slog.Error("sound", "err", err)
		http.Error(w, "the sound files are not accessible; see the log", http.StatusInternalServerError)
	}
}

// export sends the messages in one zip file. It is made while it is sent, so
// an error on the way cuts the connection: the file is not to look complete.
func export(store *voicemail.Store, what string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "GET only", http.StatusMethodNotAllowed)
			return
		}
		if store == nil {
			http.Error(w, "the control plane has no recordings (-recordings)", http.StatusNotFound)
			return
		}
		var since int64
		if s := r.URL.Query().Get("since"); s != "" {
			var err error
			if since, err = strconv.ParseInt(s, 10, 64); err != nil {
				http.Error(w, "since: Unix time in ms", http.StatusBadRequest)
				return
			}
		}
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Disposition",
			`attachment; filename="littletad-`+what+`-`+time.Now().UTC().Format("20060102-150405")+`.zip"`)
		w.Header().Set("Cache-Control", "no-store")
		n, err := store.Export(w, since)
		if err != nil {
			slog.Error("export of the messages broke off", "messages", n, "err", err)
			panic(http.ErrAbortHandler)
		}
		slog.Info(what+" exported", "recordings", n)
	}
}

// message wraps a POST that does something to one message.
func message(f func(node, mailbox, id string) error, done string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !mayPost(w, r) {
			return
		}
		q := r.URL.Query()
		if err := f(q.Get("node"), q.Get("mailbox"), q.Get("id")); err != nil {
			messageError(w, err)
			return
		}
		slog.Info("message "+done, "node", q.Get("node"), "mailbox", q.Get("mailbox"), "message", q.Get("id"))
		w.Write([]byte(done + "\n"))
	}
}

func messageError(w http.ResponseWriter, err error) {
	if errors.Is(err, fs.ErrNotExist) {
		http.Error(w, "no such message", http.StatusNotFound)
		return
	}
	slog.Error("message", "err", err)
	http.Error(w, "the recordings are not accessible; see the log", http.StatusInternalServerError)
}

// mayPost refuses anything but a POST from our own page or a program.
func mayPost(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return false
	}
	if !sameOrigin(r) {
		http.Error(w, "cross-site request refused", http.StatusForbidden)
		return false
	}
	return true
}

// httpError is an error with its HTTP status.
type httpError struct {
	code int
	msg  string
}

func (e *httpError) Error() string { return e.msg }

func errBadRequest(msg string) error { return &httpError{http.StatusBadRequest, msg} }
func errNotFound(msg string) error   { return &httpError{http.StatusNotFound, msg} }

// invite has the node call somebody into a room. The number comes in the
// body, not in the URL, which ends up in logs.
func invite(n *node.Node, r *http.Request) (string, error) {
	room, account, to := r.URL.Query().Get("room"), r.PostFormValue("account"), r.PostFormValue("to")
	if room == "" || account == "" || strings.TrimSpace(to) == "" {
		return "", errBadRequest("room, account and to required")
	}
	err := n.Invite(r.Context(), room, account, to)
	switch {
	case errors.Is(err, node.ErrInvalid):
		return "", errBadRequest(err.Error())
	case errors.Is(err, node.ErrForbidden):
		return "", &httpError{http.StatusForbidden, err.Error()}
	case err != nil:
		return "", err
	}
	return "calling", nil
}

// action wraps a POST handler that acts on one node (?node=ID): it checks
// the method and the origin, finds the node and turns errors into
// statuses (a refusal from the node is 502).
func action(reg *node.Registry, f func(*node.Node, *http.Request) (string, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !mayPost(w, r) {
			return
		}
		n := reg.Node(r.URL.Query().Get("node"))
		if n == nil {
			http.Error(w, "no such node", http.StatusNotFound)
			return
		}
		msg, err := f(n, r)
		if err != nil {
			code := http.StatusBadGateway
			var he *httpError
			if errors.As(err, &he) {
				code = he.code
			}
			http.Error(w, err.Error(), code)
			return
		}
		slog.Info("api", "path", r.URL.Path, "node", n.ID, "query", r.URL.RawQuery, "result", msg)
		w.Write([]byte(msg + "\n"))
	}
}

// maxEdit bounds a file sent to an editor endpoint.
const maxEdit = 1 << 20

// editor serves a file the page can edit: GET returns it (with
// X-Read-Only saying why it cannot be saved here), POST checks and saves
// it, then sends node.configure again to the nodes (set says which one,
// "" for all). If a node refuses the new configuration, the old file is
// put back and sent again, and the answer is the refusal. may, if not nil,
// says why nothing can be saved now.
func editor(reg *node.Registry, may func() error, get func(*http.Request) ([]byte, error, error),
	set func(*http.Request, []byte) (*config.Change, string, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			b, ro, err := get(r)
			if errors.Is(err, os.ErrNotExist) {
				http.Error(w, "no such file", http.StatusNotFound)
				return
			}
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			if may != nil && ro == nil {
				ro = may()
			}
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			if ro != nil {
				w.Header().Set("X-Read-Only", ro.Error())
			}
			w.Write(b)
		case http.MethodPost:
			if !sameOrigin(r) {
				http.Error(w, "cross-site request refused", http.StatusForbidden)
				return
			}
			if may != nil {
				if err := may(); err != nil {
					http.Error(w, err.Error(), http.StatusConflict)
					return
				}
			}
			b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxEdit))
			if err != nil {
				http.Error(w, err.Error(), http.StatusRequestEntityTooLarge)
				return
			}
			c, id, err := set(r, b)
			saved(w, r, reg, c, id, err)
		default:
			http.Error(w, "GET or POST", http.StatusMethodNotAllowed)
		}
	}
}

// saved answers a change of the configuration (c, or err why there is none):
// it goes to node id ("": all), or is taken back if a node refuses it.
func saved(w http.ResponseWriter, r *http.Request, reg *node.Registry, c *config.Change, id string, err error) {
	switch {
	case errors.Is(err, os.ErrNotExist):
		http.Error(w, "no such file or account", http.StatusNotFound)
		return
	case errors.Is(err, config.ErrReadOnly):
		http.Error(w, err.Error(), http.StatusConflict)
		return
	case err != nil:
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if c.Unused {
		slog.Info("api", "path", r.URL.Path, "query", r.URL.RawQuery, "result", "saved")
		w.Write([]byte("saved; no account answers with it yet\n"))
		return
	}
	ok, err := apply(r.Context(), reg, c, id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	slog.Info("api", "path", r.URL.Path, "query", r.URL.RawQuery, "result", "saved", "nodes", ok)
	if len(ok) == 0 {
		w.Write([]byte("saved; no node connected to take it\n"))
		return
	}
	fmt.Fprintf(w, "saved; sent to %s\n", strings.Join(ok, ", "))
}

// apply sends node id ("": all) the configuration as c has changed it, and
// says which took it. If one refuses, c is undone.
func apply(ctx context.Context, reg *node.Registry, c *config.Change, id string) ([]string, error) {
	ok, refused := reg.Reconfigure(ctx, id)
	if len(refused) == 0 {
		return ok, nil
	}
	var msg []string
	for n, e := range refused {
		msg = append(msg, "node "+n+": "+e.Error())
	}
	sort.Strings(msg)
	if err := c.Undo(); err != nil {
		msg = append(msg, "and the old file could not be put back: "+err.Error())
	} else {
		reg.Reconfigure(context.Background(), id)
		msg = append(msg, "nothing was changed")
	}
	return nil, errors.New("refused: " + strings.Join(msg, "; "))
}

var errNoPassword = errors.New("the page has no password (WEB_PASSWORD), so SIP accounts cannot be changed on it")

var errScenarioNoPassword = errors.New("the page has no password (WEB_PASSWORD), so scenarios cannot be changed on it")

// scenario is a POST that adds or deletes a scenario file.
func scenario(may func() error, f func(http.ResponseWriter, *http.Request) (string, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !mayPost(w, r) {
			return
		}
		if err := may(); err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		done, err := f(w, r)
		switch {
		case err == nil:
			slog.Info("api", "path", r.URL.Path, "query", r.URL.RawQuery, "result", done)
			w.Write([]byte(done + "\n"))
		case errors.Is(err, os.ErrNotExist):
			http.Error(w, "no such scenario", http.StatusNotFound)
		case errors.Is(err, config.ErrReadOnly):
			http.Error(w, err.Error(), http.StatusConflict)
		default:
			http.Error(w, err.Error(), http.StatusBadRequest)
		}
	}
}

// account serves the page's form for a SIP account: GET what is in it and
// what it offers, POST saves it. Neither shows a password.
func account(reg *node.Registry, store *config.Store, may func() error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, name := r.URL.Query().Get("node"), r.URL.Query().Get("account")
		if r.Method == http.MethodGet {
			var out struct {
				config.Form
				Scenarios []string `json:"scenarios"`
				Nodes     []string `json:"nodes"`
			}
			if name != "" {
				var err error
				if out.Form, err = store.AccountForm(id, name); err != nil {
					saved(w, r, reg, nil, id, err)
					return
				}
			}
			out.Scenarios, out.Nodes = store.Scenarios(), store.File().NodeIDs()
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			json.NewEncoder(w).Encode(out)
			return
		}
		if !mayPost(w, r) {
			return
		}
		if err := may(); err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		var form config.Form
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxEdit))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&form); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		c, err := store.SetAccount(id, name, form)
		saved(w, r, reg, c, id, err)
	}
}

// room serves the page's form for a conference room.
func room(reg *node.Registry, store *config.Store, may func() error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.URL.Query().Get("room")
		if r.Method == http.MethodGet {
			rm, err := store.Room(id)
			if err != nil {
				http.Error(w, "no such room", http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			json.NewEncoder(w).Encode(rm)
			return
		}
		if !mayPost(w, r) {
			return
		}
		if err := may(); err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		var rm proto.Room
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxEdit))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&rm); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		c, err := store.SetRoom(id, rm)
		saved(w, r, reg, c, "", err)
	}
}

func deleteRoom(reg *node.Registry, store *config.Store, may func() error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !mayPost(w, r) {
			return
		}
		if err := may(); err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		id := r.URL.Query().Get("room")
		for _, live := range reg.Snapshot().Rooms {
			if live.Name == id {
				http.Error(w, "somebody is in this room: end it first (Calls)", http.StatusConflict)
				return
			}
		}
		c, err := store.DeleteRoom(id)
		saved(w, r, reg, c, "", err)
	}
}

// invitation serves how to get into a room (GET), or mails it (POST). The
// text is made here, so nothing else can be sent with the owner's mail.
func invitation(store *config.Store, mailing *mail.Service, may func() error) http.HandlerFunc {
	type way struct {
		Node   string `json:"node"`
		Number string `json:"number"`
		Text   string `json:"text"`
		PIN    bool   `json:"pin"` // the caller is asked for it
	}
	return func(w http.ResponseWriter, r *http.Request) {
		rm, err := store.Room(r.URL.Query().Get("room"))
		if err != nil {
			http.Error(w, "no such room", http.StatusNotFound)
			return
		}
		ways := []way{}
		for _, x := range store.File().Ways(rm.Room) {
			ways = append(ways, way{x.Node, x.Number, x.Text(rm), x.PIN})
		}
		if r.Method == http.MethodGet {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			json.NewEncoder(w).Encode(struct {
				Name string `json:"name"`
				Ways []way  `json:"ways"`
				Mail bool   `json:"mail"`
			}{rm.Title(), ways, mailing.On() && may() == nil})
			return
		}
		if !mayPost(w, r) {
			return
		}
		if err := may(); err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		var form struct{ Number, To string }
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxEdit)).Decode(&form); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		for _, x := range ways {
			if x.Number != form.Number {
				continue
			}
			err := mailing.Send(r.Context(), form.To, "Conference call: "+rm.Title(), x.Text)
			switch {
			case err == nil:
				slog.Info("invitation mailed", "room", rm.Room)
				w.Write([]byte("sent\n"))
			case mail.Sent(err):
				slog.Warn("invitation", "room", rm.Room, "err", err)
				http.Error(w, err.Error(), http.StatusBadGateway)
			case errors.Is(err, mail.ErrOff):
				http.Error(w, err.Error(), http.StatusConflict)
			default:
				http.Error(w, err.Error(), http.StatusBadRequest)
			}
			return
		}
		http.Error(w, "this number does not lead into the room any more", http.StatusBadRequest)
	}
}

var errMailNoPassword = errors.New("the page has no password (WEB_PASSWORD), so mail cannot be set up on it")

// mailSettings serves the page's form for mail: GET the settings, without the
// password, and why they cannot be changed; POST saves them.
func mailSettings(s *mail.Service, may func() error) http.HandlerFunc {
	save := mailAction(s, may, "saved; new messages are mailed", func(_ *http.Request, c mail.Config) error { return s.Set(c) })
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || s == nil {
			save(w, r)
			return
		}
		out := struct {
			mail.View
			ReadOnly string `json:"read_only"`
			CanTest  bool   `json:"can_test"`
		}{View: s.View(), CanTest: may() == nil}
		err := s.Writable()
		if err == nil || !out.Fixed && !out.CanTest {
			err = may()
		}
		if err != nil {
			out.ReadOnly = err.Error()
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		json.NewEncoder(w).Encode(out)
	}
}

// mailAction is a POST with the mail settings of the form, or an empty body.
func mailAction(s *mail.Service, may func() error, done string, f func(*http.Request, mail.Config) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s == nil {
			http.Error(w, "the control plane has no recordings (-recordings)", http.StatusNotFound)
			return
		}
		if !mayPost(w, r) {
			return
		}
		if err := may(); err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		var c mail.Config
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxEdit))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&c); err != nil && !errors.Is(err, io.EOF) {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		err := f(r, c)
		switch {
		case err == nil:
			slog.Info("api", "path", r.URL.Path, "result", done)
			w.Write([]byte(done + "\n"))
		case mail.Sent(err):
			slog.Warn("test mail", "err", err)
			http.Error(w, err.Error(), http.StatusBadGateway)
		case errors.Is(err, mail.ErrFixed), errors.Is(err, config.ErrReadOnly):
			http.Error(w, err.Error(), http.StatusConflict)
		default:
			http.Error(w, err.Error(), http.StatusBadRequest)
		}
	}
}

func deleteAccount(reg *node.Registry, store *config.Store, may func() error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !mayPost(w, r) {
			return
		}
		if err := may(); err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		id := r.URL.Query().Get("node")
		c, err := store.DeleteAccount(id, r.URL.Query().Get("account"))
		saved(w, r, reg, c, id, err)
	}
}

// callOf finds ?call=ID on the node.
func callOf(n *node.Node, r *http.Request) (*node.Call, error) {
	id := r.URL.Query().Get("call")
	if id == "" {
		return nil, errBadRequest("call required")
	}
	c := n.Call(id)
	if c == nil {
		return nil, errNotFound("no such call")
	}
	return c, nil
}

// sameOrigin refuses requests a browser sends from another site: such a
// page could otherwise press our buttons with the user's (proxy) login.
// Clients that are not browsers (curl) send neither header and pass.
func sameOrigin(r *http.Request) bool {
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
		return false
	}
	if o := r.Header.Get("Origin"); o != "" {
		u, err := url.Parse(o)
		if err != nil || u.Host != r.Host {
			return false
		}
	}
	return true
}

// setupLog picks the format of the log lines: text, the log package's
// lines with key=value pairs, or json, one object per line in UTC with
// app "control" (the node writes the same keys: time, level, msg, app).
func setupLog(format string) error {
	switch format {
	case "text":
		log.SetFlags(log.LstdFlags | log.Lmicroseconds)
	case "json":
		h := slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{
			ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
				if a.Key == slog.TimeKey && len(groups) == 0 {
					a.Value = slog.StringValue(a.Value.Time().UTC().Format("2006-01-02T15:04:05.000Z"))
				}
				return a
			},
		})
		slog.SetDefault(slog.New(h).With("app", "control"))
	default:
		return fmt.Errorf("log format %q: text or json", format)
	}
	return nil
}

func fatal(what string, err error) {
	slog.Error(what, "err", err)
	os.Exit(1)
}

func envOr(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}

// isSet reads an on/off variable: anything but nothing and 0 is on.
func isSet(v string) bool { return v != "" && v != "0" }

func parseTokens(s string) map[string]string {
	m := map[string]string{}
	for _, kv := range strings.Split(s, ",") {
		if k, v, ok := strings.Cut(strings.TrimSpace(kv), "="); ok && k != "" {
			m[k] = v
		}
	}
	return m
}

// short is the tail of a call id: UUIDv7 ids share their first digits.
func short(id string) string {
	if len(id) > 8 {
		return id[len(id)-8:]
	}
	return id
}

// since formats the time since t, "" for a zero t.
func since(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return dur(time.Since(t))
}

func dur(d time.Duration) string {
	d = d.Round(time.Second)
	if d < time.Hour {
		return fmt.Sprintf("%d:%02d", int(d.Minutes()), int(d.Seconds())%60)
	}
	return fmt.Sprintf("%d:%02d:%02d", int(d.Hours()), int(d.Minutes())%60, int(d.Seconds())%60)
}

// percent formats a CPU share (1.0 = one core) for the page.
func percent(v *float64) string {
	if v == nil {
		return ""
	}
	return fmt.Sprintf("%.0f%%", *v*100)
}

//go:embed status.html
var statusHTML string

// stepsJS is the scenario editor, a part of the page's script.
//
//go:embed steps.js
var stepsJS string

// pageBuild tells this page from that of another build: one that is open while
// the control plane is replaced loads itself again.
func pageBuild() string {
	return fmt.Sprintf("%08x", crc32.ChecksumIEEE([]byte(statusHTML+stepsJS)))
}

// The project's mark: docs/brand/mark.svg, and the same as a PNG on cream.
//
//go:embed favicon.svg
var markSVG string

//go:embed favicon.png
var markPNG []byte

// icon serves an embedded picture.
func icon(contentType string, data []byte) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Cache-Control", "max-age=86400")
		w.Write(data)
	}
}

// statusPage is the page and its refreshed part (status.html).
var statusPage = template.Must(template.New("status").Funcs(template.FuncMap{
	"build":   pageBuild,
	"since":   since,
	"party":   partyOf,
	"caller":  callerOf,
	"dur":     dur,
	"leaves":  leaves,
	"short":   short,
	"percent": percent,
	"moment":  func(t time.Time) string { return t.Format("2 Jan 15:04") },
	"q":       url.QueryEscape,
	"reason":  reason,
	"nomsg":   noMessage,
	"why":     why,
	"join":    strings.Join,
	"steps":   func() template.JS { return template.JS(stepsJS) },
	"prompts": func() []string { return sounds.Prompts },
	"mark":    func() template.HTML { return template.HTML(markSVG[strings.Index(markSVG, "<svg"):]) },
	"fill":    fill,
	"json": func(v any) (string, error) {
		b, err := json.Marshal(v)
		return string(b), err
	},
}).Parse(statusHTML))

// reason says why a call ended (call.ended), in words; outgoing: a call
// the node made (room.invite).
func reason(r string, outgoing bool) string {
	switch {
	case r == "no_answer":
		return "no answer"
	case r == "failed":
		return "not reached"
	case outgoing && r == "remote_hangup":
		return "they hung up"
	case outgoing && r == "canceled":
		return "call taken back"
	}
	switch r {
	case "remote_hangup":
		return "caller hung up"
	case "local_hangup":
		return "hung up here"
	case "canceled":
		return "caller gave up before the answer"
	case "rejected":
		return "not answered"
	case "transferred":
		return "transferred"
	}
	return r
}

// noMessage says why a caller who was recorded left none.
func noMessage(why string) string {
	switch why {
	case "silence":
		return "no message: only silence was heard"
	case "short":
		return "no message: too short"
	}
	return "no message"
}

// why says what the answer to a registration means ("" if it says little).
func why(code int) string {
	switch code {
	case 401, 403, 407:
		return "the server refuses the login: check the user name and the password"
	case 404:
		return "the server does not know this user; on a router: no phone has this internal number"
	case 408, 502, 503, 504:
		return "the server does not answer: check its address"
	}
	return ""
}

// fill is n of max in percent, for a bar.
func fill(n, max int) int {
	if max <= 0 {
		return 0
	}
	if n >= max {
		return 100
	}
	return n * 100 / max
}
