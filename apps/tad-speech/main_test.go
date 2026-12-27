// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// piper is a program that takes the same arguments, writes them down with
// what it is to say, and always says the same (speech.wav). "slow" keeps it busy, "broken" is an error.
const piper = `#!/bin/sh
while [ $# -gt 0 ]; do
  case $1 in
    --model) model=$2 ;;
    --length_scale) scale=$2 ;;
    --output_file) out=$2 ;;
  esac
  shift 2
done
text=$(cat)
case $text in
  slow) exec sleep 30 ;;
  broken) echo "no such phoneme" >&2; exit 1 ;;
esac
printf '%s|%s|%s' "$(basename "$model")" "$scale" "$text" > "$(dirname "$0")/asked"
cat "$(dirname "$0")/speech.wav" > "$out"
`

// float32 is a WAV file as Piper writes it.
func float32WAV(samples ...float32) string {
	b := []byte("RIFF....WAVEfmt \x10\x00\x00\x00\x03\x00\x01\x00")
	for _, v := range []uint32{22050, 22050 * 4, 32<<16 | 4} {
		b = binary.LittleEndian.AppendUint32(b, v)
	}
	b = binary.LittleEndian.AppendUint32(append(b, "data"...), uint32(len(samples)*4))
	for _, v := range samples {
		b = binary.LittleEndian.AppendUint32(b, math.Float32bits(v))
	}
	return string(b)
}

func start(t *testing.T) (string, string, context.CancelFunc) {
	t.Helper()
	dir := t.TempDir()
	program := filepath.Join(dir, "piper")
	for name, text := range map[string]string{
		"piper":             piper,
		"speech.wav":        float32WAV(0, 0.1, -0.5, 0),
		"de_DE-a.onnx":      "",
		"ru_RU-b.onnx":      "",
		"other.txt":         "",
		"de_DE-a.onnx.json": `{"dataset": "a", "language": {"name_native": "Deutsch"}}`,
		"ru_RU-b.onnx.json": `{"dataset": "b", "language": {"name_native": "Русский"}}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	ctx, stop := context.WithCancel(context.Background())
	srv := httptest.NewServer(newSpeaker(program, dir).handler(ctx))
	t.Cleanup(func() { stop(); srv.Close() })
	return srv.URL, dir, stop
}

func post(t *testing.T, url, body string) (int, string) {
	t.Helper()
	r, err := http.Post(url+"/speak", "application/json", strings.NewReader(body))
	if err != nil {
		t.Error(err)
		return 0, ""
	}
	defer r.Body.Close()
	b, _ := io.ReadAll(r.Body)
	return r.StatusCode, string(b)
}

func TestVoices(t *testing.T) {
	url, _, _ := start(t)
	r, err := http.Get(url + "/voices")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	b, _ := io.ReadAll(r.Body)
	want := `[{"id":"de_DE-a","name":"a","language":"Deutsch"},{"id":"ru_RU-b","name":"b","language":"Русский"}]`
	if strings.TrimSpace(string(b)) != want {
		t.Errorf("%s", b)
	}
}

func TestSpeak(t *testing.T) {
	url, dir, _ := start(t)
	for _, c := range []struct {
		body string
		code int
		want string
	}{
		{`{"text": "Guten Tag.\nWir sind da.\n", "voice": "de_DE-a"}`, 200, "de_DE-a.onnx|1.000|Guten Tag. Wir sind da."},
		{`{"text": "--help", "voice": "ru_RU-b", "pace": 0.8}`, 200, "ru_RU-b.onnx|1.250|--help"},
		{`{"text": "...", "voice": "de_DE-a"}`, 400, "there is nothing to say in this text"},
		{`{"text": "x", "voice": "../de_DE-a"}`, 400, "there is no such voice"},
		{`{"text": "x", "voice": "de_DE-a", "pace": 3}`, 400, "pace: 0.5 to 2"},
		{`{"text": "broken", "voice": "de_DE-a"}`, 500, "speaking failed, see the log"},
		{`{"text": "` + strings.Repeat("x", maxBody) + `", "voice": "de_DE-a"}`, 400, "http: request body too large"},
	} {
		code, got := post(t, url, c.body)
		if code == 200 {
			if len(got) != header+4*2 || got[:4] != "RIFF" {
				t.Errorf("%.60s: %q", c.body, got)
			}
			b, _ := os.ReadFile(filepath.Join(dir, "asked"))
			got = string(b)
		}
		if got = strings.TrimSpace(got); code != c.code || got != c.want {
			t.Errorf("%.60s: %d %s", c.body, code, got)
		}
	}
	if code, _ := post(t, url, `nothing`); code != 400 {
		t.Error("no JSON:", code)
	}
}

func TestPCM16(t *testing.T) {
	b, err := pcm16([]byte(float32WAV(0, 0.25, -0.5, 0.1)))
	if err != nil {
		t.Fatal(err)
	}
	var h struct {
		RIFF       [4]byte
		Size       uint32
		WAVE, Fmt  [4]byte
		FmtSize    uint32
		Kind, Chan uint16
		Rate, Per  uint32
		Block, Bit uint16
		Data       [4]byte
		DataSize   uint32
		Samples    [4]int16
	}
	if err := binary.Read(bytes.NewReader(b), binary.LittleEndian, &h); err != nil {
		t.Fatal(err)
	}
	if int(h.Size) != len(b)-8 || h.Kind != 1 || h.Chan != 1 || h.Rate != 22050 || h.Per != 44100 ||
		h.Block != 2 || h.Bit != 16 || h.DataSize != 8 || h.Samples != [4]int16{0, 11468, -22937, 4587} {
		t.Errorf("%+v", h)
	}
	if _, err := pcm16([]byte(float32WAV(0, 0))); err != nil {
		t.Error("silence:", err)
	}
	for _, bad := range []string{"", "RIFF", string(b)} {
		if _, err := pcm16([]byte(bad)); err == nil {
			t.Errorf("%.10q taken", bad)
		}
	}
}

// Who comes next does not wait for what nobody wants any more.
func TestGivenUp(t *testing.T) {
	url, _, stop := start(t)
	const slow = `{"text": "slow", "voice": "de_DE-a"}`
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	r, _ := http.NewRequestWithContext(ctx, "POST", url+"/speak", strings.NewReader(slow))
	if _, err := http.DefaultClient.Do(r); err == nil {
		t.Fatal("spoken at once")
	}
	began := time.Now()
	if code, _ := post(t, url, `{"text": "x", "voice": "de_DE-a"}`); code != 200 {
		t.Error(code)
	}
	time.AfterFunc(300*time.Millisecond, stop) // the server is stopped
	if code, _ := post(t, url, slow); code != 503 {
		t.Error("while stopping:", code)
	}
	if d := time.Since(began); d > 5*time.Second {
		t.Error("it took", d)
	}
}
