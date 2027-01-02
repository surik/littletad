// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

package node

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"syscall"
	"time"

	"littletad/tad-control/internal/voicemail"
)

// FilesPath is where the files of remote nodes are (docs/protocol.md 3.5).
const FilesPath = "/v1/node/"

// Files serves the nodes that share no directories with us. sound opens one
// of the owner's sounds; receive takes a recording.
func (r *Registry) Files(sound func(name string) (*os.File, error),
	receive func(node, file string, size int64, body io.Reader) error) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		id, code, err := r.whose(req)
		if err != nil {
			slog.Warn("node refused", "remote", remoteAddr(req), "path", req.URL.Path, "err", err)
			http.Error(w, err.Error(), code)
			return
		}
		what, name, _ := strings.Cut(strings.TrimPrefix(req.URL.Path, FilesPath), "/")
		switch {
		case what == "sounds" && req.Method == http.MethodGet:
			f, err := sound(name)
			if err != nil {
				http.Error(w, "no such sound", http.StatusNotFound)
				return
			}
			defer f.Close()
			slog.Debug("sound sent", "node", id, "file", name)
			w.Header().Set("Content-Type", "audio/wav")
			http.ServeContent(w, req, "", time.Time{}, f)
		case what == "recordings" && req.Method == http.MethodPut:
			if req.ContentLength < 0 {
				http.Error(w, "how long is it?", http.StatusLengthRequired)
				return
			}
			err := receive(id, name, req.ContentLength, &patient{req.Body, http.NewResponseController(w)})
			if err != nil {
				code := refusal(err)
				slog.Warn("recording not taken", "node", id, "file", name, "err", err)
				msg := err.Error()
				if code >= 500 { // may have a path in it
					msg = http.StatusText(code) + "; see the control plane's log"
				}
				http.Error(w, msg, code)
				return
			}
			if strings.HasSuffix(name, ".json") {
				slog.Info("recording received", "node", id, "file", strings.TrimSuffix(name, ".json"))
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, req)
		}
	})
}

// stalled is how long a recording may stand still on its way.
const stalled = time.Minute

// patient reads a body as long as something comes.
type patient struct {
	io.Reader
	c *http.ResponseController
}

func (p *patient) Read(b []byte) (int, error) {
	_ = p.c.SetReadDeadline(time.Now().Add(stalled))
	return p.Reader.Read(b)
}

// refusal: 400, 409, 413 and 422 are about this recording, which then stays
// on the node; with the others the node tries again.
func refusal(err error) int {
	for _, c := range []struct {
		err  error
		code int
	}{
		{voicemail.ErrName, http.StatusBadRequest},
		{voicemail.ErrSize, http.StatusRequestEntityTooLarge},
		{voicemail.ErrContent, http.StatusUnprocessableEntity},
		{voicemail.ErrExists, http.StatusConflict},
		{voicemail.ErrNoAudio, http.StatusPreconditionFailed},
		{voicemail.ErrBusy, http.StatusServiceUnavailable},
		{syscall.ENOSPC, http.StatusInsufficientStorage},
	} {
		if errors.Is(err, c.err) {
			return c.code
		}
	}
	return http.StatusInternalServerError
}

// whose is the node that asks: as in hello, its id and the token for it.
func (r *Registry) whose(req *http.Request) (id string, code int, err error) {
	if code, err := r.admit(req); err != nil {
		return "", code, err
	}
	id = req.Header.Get("Tad-Node")
	if id == "" {
		return "", http.StatusBadRequest, errors.New("no Tad-Node")
	}
	token := strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer ")
	if !r.mayBe(id, token, throughProxy(req)) {
		return "", http.StatusUnauthorized, errors.New("bad node id or token")
	}
	return id, 0, nil
}
