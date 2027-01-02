// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

// Command tad-notification brings the messages callers leave into a chat: at Telegram
// so far, with a bot of one's own.
//
// The control plane talks to it, never the other way round:
//
//	POST /sync          bot.News: which messages there are, and how the nodes are
//	                    -> {"want": bot.Wishes, "services": {"telegram": bot.Summary}}
//	PUT  /audio?node=ID&mailbox=NAME&id=ID   a recording it was asked for (WAV)
//	GET  /healthz
//
// and hands over what the page asks for:
//
//	GET  /settings/telegram             bot.View: all but the token
//	POST /settings/telegram             {"token", "zone"}: connect
//	POST /settings/telegram/code        a new code that adds a chat
//	POST /settings/telegram/code/off
//	POST /settings/telegram/chat        {"id", "mailboxes"}; null: all
//	POST /settings/telegram/chat/remove {"id"}
//	POST /settings/telegram/notice      {"notice"}: true: chats are only told that
//	                                    there is a message
//	POST /settings/telegram/test
//	POST /settings/telegram/off         the token and the chats are deleted
//
// It asks nobody who they are: only the control plane may reach it.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata"

	"littletad/tad-notification/internal/bot"
	"littletad/tad-notification/internal/opus"
	"littletad/tad-notification/internal/telegram"
)

// version is set by the build (-ldflags "-X main.version=1.2.3"), from git.
var version = "dev"

const maxBody = 16 << 20 // the list of messages

func main() {
	listen := flag.String("listen", ":8091", "address to listen on")
	dir := flag.String("data", "/var/lib/littletad/notification", "directory for the tokens and the chats")
	api := flag.String("telegram-api", envOr("TAD_TELEGRAM_API", telegram.API), "Telegram's server, or one of your own (default from TAD_TELEGRAM_API)")
	encoder := flag.String("opusenc", "opusenc", "the program that makes voice messages")
	logFormat := flag.String("log-format", envOr("TAD_LOG_FORMAT", "text"), "log lines: text or json (default from TAD_LOG_FORMAT)")
	flag.Parse()
	if err := setupLog(*logFormat); err != nil {
		fmt.Fprintln(os.Stderr, "notification:", err)
		os.Exit(2)
	}
	zone := os.Getenv("TZ")
	if _, err := time.LoadLocation(zone); err != nil {
		slog.Error("TZ", "err", err)
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	b := &bots{
		services: map[string]*bot.Service{
			"telegram": bot.Open("Telegram", filepath.Join(*dir, "telegram.json"), zone,
				func(token string) (bot.Messenger, error) { return telegram.New(*api, token) }),
		},
		encode: func(ctx context.Context, wav io.Reader) ([]byte, error) { return opus.Encode(ctx, *encoder, wav) },
	}

	srv := &http.Server{Addr: *listen, Handler: b.handler(ctx), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		slog.Info("listening", "version", version, "addr", *listen)
		if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
			slog.Error("listen", "err", err)
			os.Exit(1)
		}
	}()
	<-ctx.Done()
	stopping, done := context.WithTimeout(context.Background(), 5*time.Second)
	defer done()
	srv.Shutdown(stopping)
	for _, s := range b.services {
		s.Close()
	}
}

type bots struct {
	services map[string]*bot.Service
	encode   func(context.Context, io.Reader) ([]byte, error)
}

// handler serves until ctx ends; then it gives up what is being sent.
func (b *bots) handler(ctx context.Context) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok\n")) })
	mux.HandleFunc("POST /sync", func(w http.ResponseWriter, r *http.Request) {
		var n bot.News
		if !read(w, r, &n) {
			return
		}
		var out struct {
			Want     bot.Wishes             `json:"want"`
			Services map[string]bot.Summary `json:"services"`
		}
		out.Services = map[string]bot.Summary{}
		for name, s := range b.services {
			own := n
			own.Messages = slices.Clone(n.Messages)
			x := s.Sync(own)
			out.Want.Messages = out.Want.Messages || x.Messages
			out.Want.Audio = join(out.Want.Audio, x.Audio)
			out.Want.Heard = join(out.Want.Heard, x.Heard)
			out.Want.Delete = join(out.Want.Delete, x.Delete)
			out.Services[name] = s.Summary()
		}
		answer(w, out)
	})
	mux.HandleFunc("PUT /audio", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		ref := bot.Ref{Node: q.Get("node"), Mailbox: q.Get("mailbox"), ID: q.Get("id")}
		ogg, err := b.encode(r.Context(), r.Body)
		if r.Context().Err() != nil { // the recording did not arrive whole
			return
		}
		if err != nil {
			slog.Error("the recording cannot be read", "message", ref.ID, "err", err)
		}
		for _, s := range b.services {
			s.Deliver(ctx, ref, ogg)
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/settings/{service}/{what...}", b.settings)
	mux.HandleFunc("/settings/{service}", b.settings)
	return mux
}

func join(a, b []bot.Ref) []bot.Ref {
	for _, r := range b {
		if !slices.Contains(a, r) {
			a = append(a, r)
		}
	}
	return a
}

func (b *bots) settings(w http.ResponseWriter, r *http.Request) {
	s := b.services[r.PathValue("service")]
	if s == nil {
		http.NotFound(w, r)
		return
	}
	if r.Method == http.MethodGet && r.PathValue("what") == "" {
		answer(w, s.View())
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var in struct {
		Token     string   `json:"token"`
		Zone      string   `json:"zone"`
		ID        string   `json:"id"`
		Mailboxes []string `json:"mailboxes"`
		Notice    *bool    `json:"notice"`
	}
	if !read(w, r, &in) {
		return
	}
	var err error
	switch r.PathValue("what") {
	case "":
		err = s.Connect(r.Context(), in.Token, in.Zone)
	case "code":
		err = s.NewCode()
	case "code/off":
		s.NoCode()
	case "chat":
		err = s.SetMailboxes(in.ID, in.Mailboxes)
	case "chat/remove":
		err = s.RemoveChat(r.Context(), in.ID)
	case "notice":
		if in.Notice == nil {
			http.Error(w, "notice: true or false", http.StatusBadRequest)
			return
		}
		err = s.SetNotice(*in.Notice)
	case "test":
		err = s.Test(r.Context())
	case "off":
		err = s.Off()
	default:
		http.NotFound(w, r)
		return
	}
	if errors.Is(err, bot.ErrInvalid) {
		http.Error(w, strings.TrimPrefix(err.Error(), bot.ErrInvalid.Error()+": "), http.StatusBadRequest)
		return
	}
	if err != nil {
		slog.Error("settings", "err", err)
		http.Error(w, "the bot cannot save its settings: see its log", http.StatusInternalServerError)
		return
	}
	answer(w, s.View())
}

// read decodes the body, which may be empty.
func read(w http.ResponseWriter, r *http.Request, v any) bool {
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody)).Decode(v)
	if err != nil && !errors.Is(err, io.EOF) {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return false
	}
	return true
}

func answer(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func envOr(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}

// setupLog is the control plane's.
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
		slog.SetDefault(slog.New(h).With("app", "notification"))
	default:
		return fmt.Errorf("log format %q: text or json", format)
	}
	return nil
}
