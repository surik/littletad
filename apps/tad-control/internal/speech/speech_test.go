// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

package speech

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNew(t *testing.T) {
	if c, err := New(""); c != nil || err != nil {
		t.Error("no address:", c, err)
	}
	for _, bad := range []string{"speech:8090", "ftp://x", "http://", "::"} {
		if _, err := New(bad); err == nil {
			t.Errorf("%q taken", bad)
		}
	}
}

func TestSpeak(t *testing.T) {
	var got Text
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/voices":
			w.Write([]byte(`[{"id":"de_DE-x","name":"x","language":"Deutsch"}]`))
		case json.NewDecoder(r.Body).Decode(&got) != nil || got.Voice == "broken":
			http.Error(w, "secrets of the server", http.StatusInternalServerError)
		case got.Voice != "de_DE-x":
			http.Error(w, "there is no such voice", http.StatusBadRequest)
		default:
			w.Write([]byte("RIFF"))
		}
	}))
	defer srv.Close()
	c, err := New(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if v, err := c.Voices(ctx); err != nil || len(v) != 1 || v[0] != (Voice{"de_DE-x", "x", "Deutsch"}) {
		t.Error(v, err)
	}
	if b, err := c.Speak(ctx, Text{Text: " Grüße \n", Voice: "de_DE-x"}); err != nil || string(b) != "RIFF" {
		t.Error(string(b), err)
	}
	if got != (Text{"Grüße", "de_DE-x", 1}) {
		t.Errorf("sent: %+v", got)
	}
	if _, err := c.Speak(ctx, Text{Text: strings.Repeat("я", MaxText), Voice: "de_DE-x"}); err != nil {
		t.Error("the longest text:", err)
	}
	for _, bad := range []Text{
		{Voice: "de_DE-x"},
		{Text: " ", Voice: "de_DE-x"},
		{Text: strings.Repeat("я", MaxText+1), Voice: "de_DE-x"},
		{Text: "x", Voice: "de_DE-x", Pace: 3},
		{Text: "x", Voice: "other"},
	} {
		if _, err := c.Speak(ctx, bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("%.20q %q: %v", bad.Text, bad.Voice, err)
		}
	}
	if _, err := c.Speak(ctx, Text{Text: "x", Voice: "broken"}); err == nil || errors.Is(err, ErrInvalid) || strings.Contains(err.Error(), "secrets") {
		t.Error(err)
	}
	srv.Close()
	if _, err := c.Voices(ctx); err == nil {
		t.Error("voices of a server that is gone")
	}
}
