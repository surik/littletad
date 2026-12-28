// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestChoose(t *testing.T) {
	for list, want := range map[string]string{
		"de":                       "de_DE-thorsten-medium",
		"de, en":                   "de_DE-thorsten-medium en_US-ljspeech-medium en_US-norman-medium",
		"ru_RU-denis-medium ru,ru": "ru_RU-denis-medium ru_RU-dmitri-medium",
		"fr":                       "error",
		"d":                        "error",
		" , ":                      "error",
	} {
		got := []string{}
		voices, err := choose(list)
		for _, v := range voices {
			got = append(got, v.id)
		}
		if err != nil {
			got = []string{"error"}
		}
		if s := strings.Join(got, " "); s != want {
			t.Errorf("%q: %s", list, s)
		}
	}
}

func TestGet(t *testing.T) {
	retry = time.Millisecond
	asked, broken := []string{}, 1
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.Path)
		if broken > 0 {
			broken--
			http.Error(w, "later", http.StatusBadGateway)
			return
		}
		w.Write([]byte(filepath.Base(r.URL.Path)))
	}))
	defer srv.Close()
	sum := func(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }
	v := known{"de_DE-a-medium", sum("de_DE-a-medium.onnx"), sum("de_DE-a-medium.onnx.json"), sum("MODEL_CARD")}
	dir := t.TempDir()
	load := func(v known) error { return get(context.Background(), srv.URL, dir, []known{v}) }

	if err := load(v); err != nil {
		t.Fatal(err)
	}
	want := "/de/de_DE/a/medium/MODEL_CARD /de/de_DE/a/medium/MODEL_CARD /de/de_DE/a/medium/de_DE-a-medium.onnx.json /de/de_DE/a/medium/de_DE-a-medium.onnx"
	if got := strings.Join(asked, " "); got != want {
		t.Error(got)
	}
	for _, f := range []string{"de_DE-a-medium.onnx", "de_DE-a-medium.onnx.json", "de_DE-a-medium.MODEL_CARD"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Error(err)
		}
	}

	asked = nil
	if err := load(v); err != nil || len(asked) != 0 {
		t.Error("loaded again:", asked, err)
	}
	// cut off by a crash: only that file again
	os.WriteFile(filepath.Join(dir, "de_DE-a-medium.onnx"), []byte("de_"), 0o644)
	if err := load(v); err != nil || len(asked) != 1 {
		t.Error("half a file:", asked, err)
	}

	v.id, v.model = "de_DE-b-medium", sum("something else")
	v.about = sum("de_DE-b-medium.onnx.json")
	if err := load(v); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Error("another file than expected:", err)
	}
	if files, _ := filepath.Glob(filepath.Join(dir, "*b-medium.onnx")); len(files) != 0 {
		t.Error("kept:", files)
	}
	if files, _ := filepath.Glob(filepath.Join(dir, ".loading*")); len(files) != 0 {
		t.Error("left over:", files)
	}
}
