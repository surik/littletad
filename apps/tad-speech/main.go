// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

// Command tad-speech turns text into speech for the control plane's page. It
// runs Piper's own program for each text, so that nothing but this server is
// in memory between two of them:
//
//	GET  /voices   [{"id": "de_DE-thorsten-medium", "name": "thorsten", "language": "Deutsch"}, …]
//	POST /speak    {"text": "…", "voice": ID, "pace": 1} -> a WAV file; pace: 0.5 (slow) to 2
//	GET  /healthz
//
// Only the control plane talks to it: it asks nobody who they are.
//
// With -get it loads voices into their directory instead, and exits.
package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"log/slog"
	"math"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"
)

// version is set by the build (-ldflags "-X main.version=1.2.3"), from git.
var version = "dev"

const maxBody = 64 << 10 // the control plane has a limit for the text itself

var errInvalid = errors.New("invalid")

func main() {
	listen := flag.String("listen", ":8090", "address to listen on")
	piper := flag.String("piper", "piper", "Piper's program")
	voices := flag.String("voices", "/usr/share/littletad/voices", "directory with the voices, NAME.onnx and NAME.onnx.json each")
	want := flag.String("get", "", "load these voices into that directory and exit: languages (en, de, ru) or names, with commas")
	logFormat := flag.String("log-format", envOr("TAD_LOG_FORMAT", "text"), "log lines: text or json (default from TAD_LOG_FORMAT)")
	flag.Parse()
	if err := setupLog(*logFormat); err != nil {
		fmt.Fprintln(os.Stderr, "speech:", err)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if *want != "" {
		list, err := choose(*want)
		if err == nil {
			err = get(ctx, source, *voices, list)
		}
		if err != nil {
			slog.Error("voices", "err", err)
			os.Exit(1)
		}
		return
	}
	s := newSpeaker(*piper, *voices)
	list, err := s.voices()
	if err == nil && len(list) == 0 {
		err = errors.New("there are none in " + *voices + ": get some with -get")
	}
	if err != nil {
		slog.Error("voices", "err", err)
		os.Exit(1)
	}

	// what is being spoken when ctx ends is given up: nobody can hear it any more
	srv := &http.Server{Addr: *listen, Handler: s.handler(ctx), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		slog.Info("listening", "version", version, "addr", *listen, "voices", len(list))
		if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
			slog.Error("listen", "err", err)
			os.Exit(1)
		}
	}()
	<-ctx.Done()
	stopping, done := context.WithTimeout(context.Background(), 5*time.Second)
	defer done()
	srv.Shutdown(stopping)
}

type voice struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Language string `json:"language"` // as those who speak it call it
}

type text struct {
	Text  string  `json:"text"`
	Voice string  `json:"voice"`
	Pace  float64 `json:"pace"`
}

type speaker struct {
	piper, dir string
	turn       chan struct{} // one at a time: each takes all processors, and 200 MB
}

func newSpeaker(piper, dir string) *speaker {
	return &speaker{piper, dir, make(chan struct{}, 1)}
}

func (s *speaker) voices() ([]voice, error) {
	files, err := filepath.Glob(filepath.Join(s.dir, "*.onnx"))
	if err != nil {
		return nil, err
	}
	list := []voice{}
	for _, f := range files {
		b, err := os.ReadFile(f + ".json")
		if err != nil {
			return nil, err
		}
		var about struct {
			Dataset  string
			Language struct {
				Name string `json:"name_native"`
			}
		}
		if err := json.Unmarshal(b, &about); err != nil {
			return nil, fmt.Errorf("%s.json: %w", f, err)
		}
		list = append(list, voice{strings.TrimSuffix(filepath.Base(f), ".onnx"), about.Dataset, about.Language.Name})
	}
	return list, nil
}

// speak returns a WAV file.
func (s *speaker) speak(ctx context.Context, t text) ([]byte, error) {
	if t.Pace == 0 {
		t.Pace = 1
	}
	if t.Pace < 0.5 || t.Pace > 2 {
		return nil, fmt.Errorf("%w: pace: 0.5 to 2", errInvalid)
	}
	list, err := s.voices()
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(list, func(v voice) bool { return v.ID == t.Voice }) {
		return nil, fmt.Errorf("%w: there is no such voice", errInvalid)
	}
	if !strings.ContainsFunc(t.Text, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) {
		return nil, fmt.Errorf("%w: there is nothing to say in this text", errInvalid)
	}

	select {
	case s.turn <- struct{}{}:
		defer func() { <-s.turn }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	dir, err := os.MkdirTemp("", "speech")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	out := filepath.Join(dir, "out.wav")
	cmd := exec.CommandContext(ctx, s.piper,
		"--model", filepath.Join(s.dir, t.Voice+".onnx"),
		"--length_scale", strconv.FormatFloat(1/t.Pace, 'f', 3, 64),
		"--output_file", out)
	// it speaks line by line, each into a file of its own: this is one line
	cmd.Stdin = strings.NewReader(strings.Join(strings.Fields(t.Text), " ") + "\n")
	var said bytes.Buffer
	cmd.Stderr = &said
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("piper: %w: %.500s", err, bytes.TrimSpace(said.Bytes()))
	}
	b, err := os.ReadFile(out)
	if err != nil {
		return nil, err
	}
	return pcm16(b)
}

const (
	header = 44  // of a WAV file, as short as it gets
	peak   = 0.7 // how loud the loudest moment is, of 1: as recordings made on the page
)

// pcm16 turns what Piper writes, 32 bit floating point, mono, into 16 bit,
// which everything reads, and makes it as loud as other sounds are.
func pcm16(b []byte) ([]byte, error) {
	le := binary.LittleEndian
	if len(b) < header+4 || string(b[8:16]) != "WAVEfmt " || string(b[36:40]) != "data" ||
		le.Uint16(b[20:]) != 3 || le.Uint16(b[22:]) != 1 || le.Uint16(b[34:]) != 32 {
		return nil, errors.New("piper: this is not the WAV file it used to write")
	}
	data := b[header:]
	n, loudest := len(data)/4, 0.0
	at := func(i int) float64 { return float64(math.Float32frombits(le.Uint32(data[i*4:]))) }
	for i := range n {
		loudest = max(loudest, math.Abs(at(i)))
	}
	if loudest == 0 {
		loudest = 1
	}
	rate := le.Uint32(b[24:])
	out := make([]byte, 0, header+n*2)
	out = append(out, "RIFF"...)
	out = le.AppendUint32(out, uint32(header-8+n*2))
	out = append(out, "WAVEfmt "...)
	out = le.AppendUint32(out, 16)
	out = le.AppendUint16(out, 1) // PCM
	out = le.AppendUint16(out, 1) // mono
	out = le.AppendUint32(out, rate)
	out = le.AppendUint32(out, rate*2)
	out = le.AppendUint16(out, 2)
	out = le.AppendUint16(out, 16)
	out = append(out, "data"...)
	out = le.AppendUint32(out, uint32(n*2))
	for i := range n {
		out = le.AppendUint16(out, uint16(int16(math.Round(at(i)/loudest*peak*math.MaxInt16))))
	}
	return out, nil
}

// handler serves until ctx ends; then it gives up what is being spoken.
func (s *speaker) handler(ctx context.Context) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok\n")) })
	mux.HandleFunc("GET /voices", func(w http.ResponseWriter, r *http.Request) {
		list, err := s.voices()
		if err != nil {
			slog.Error("voices", "err", err)
			http.Error(w, "the voices cannot be read, see the log", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(list)
	})
	mux.HandleFunc("POST /speak", func(w http.ResponseWriter, r *http.Request) {
		var t text
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody)).Decode(&t); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		wanted, cancel := context.WithCancel(r.Context())
		defer cancel()
		defer context.AfterFunc(ctx, cancel)()
		began := time.Now()
		wav, err := s.speak(wanted, t)
		// what is said is the owner's business: only its length is logged
		about := []any{"voice", t.Voice, "characters", len([]rune(t.Text)), "ms", time.Since(began).Milliseconds()}
		switch {
		case err == nil:
			slog.Info("spoken", about...)
			w.Header().Set("Content-Type", "audio/wav")
			w.Write(wav)
		case wanted.Err() != nil:
			slog.Info("given up: nobody waits for it", about...)
			http.Error(w, "stopping", http.StatusServiceUnavailable)
		case errors.Is(err, errInvalid):
			http.Error(w, strings.TrimPrefix(err.Error(), errInvalid.Error()+": "), http.StatusBadRequest)
		default:
			slog.Error("not spoken", append(about, "err", err)...)
			http.Error(w, "speaking failed, see the log", http.StatusInternalServerError)
		}
	})
	return mux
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
		slog.SetDefault(slog.New(h).With("app", "speech"))
	default:
		return fmt.Errorf("log format %q: text or json", format)
	}
	return nil
}
