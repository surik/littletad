// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"littletad/tad-notification/internal/bot"
)

const token = "123456789:AAtesttesttesttesttesttesttesttest"

// server answers each method with what is in replies, and keeps the requests.
func server(t *testing.T, replies map[string]string) (*Bot, chan string) {
	t.Helper()
	asked := make(chan string, 100)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, ok := strings.CutPrefix(r.URL.Path, "/bot"+token+"/")
		if !ok {
			t.Errorf("asked for %s", r.URL.Path)
		}
		b, _ := io.ReadAll(r.Body)
		asked <- method + " " + string(b)
		a := replies[method]
		if method == "getUpdates" && !strings.Contains(string(b), `"offset":0`) {
			<-r.Context().Done()
			return
		}
		if a == "" {
			a = `{"ok":true,"result":true}`
		}
		io.WriteString(w, a)
	}))
	t.Cleanup(srv.Close)
	b, err := New(srv.URL, token)
	if err != nil {
		t.Fatal(err)
	}
	return b, asked
}

func TestToken(t *testing.T) {
	for _, s := range []string{"", "abc", "123:short", token + "/x", "123 456:AAtesttesttesttesttesttesttesttest"} {
		if _, err := New(API, s); err == nil {
			t.Errorf("%q taken", s)
		}
	}
	// no error has the token in it
	b, _ := New("http://127.0.0.1:1", token)
	if _, err := b.Check(t.Context()); err == nil || strings.Contains(err.Error(), "AAtest") {
		t.Error(err)
	}
}

func TestErrors(t *testing.T) {
	for _, c := range []struct {
		code int
		said string
		want error
	}{
		{401, "Unauthorized", bot.ErrToken},
		{403, "Forbidden: bot was blocked by the user", bot.ErrBlocked},
		{400, "Bad Request: chat not found", bot.ErrBlocked},
		{400, "Bad Request: message can't be deleted for everyone", bot.ErrRefused},
		{409, "Conflict: terminated by other getUpdates request", bot.ErrTwice},
		{429, "Too Many Requests", bot.RetryError{After: 7 * time.Second}},
	} {
		a, _ := json.Marshal(map[string]any{"ok": false, "error_code": c.code, "description": c.said, "parameters": map[string]int{"retry_after": 7}})
		b, _ := server(t, map[string]string{"deleteMessage": string(a)})
		if err := b.Delete(t.Context(), "1", "2"); !errors.Is(err, c.want) {
			t.Errorf("%d: %v", c.code, err)
		}
	}
	b, _ := server(t, map[string]string{"editMessageCaption": `{"ok":false,"error_code":400,"description":"Bad Request: message is not modified: x"}`,
		"getWebhookInfo": `{"ok":true,"result":{"url":"https://x.example"}}`, "getMe": `{"ok":true,"result":{"id":1}}`})
	if err := b.Edit(t.Context(), "1", "2", true, "x", nil); err != nil {
		t.Error(err)
	}
	if _, err := b.Check(t.Context()); !errors.Is(err, bot.ErrTwice) {
		t.Error(err)
	}
}

func TestVoice(t *testing.T) {
	b, asked := server(t, map[string]string{"sendVoice": `{"ok":true,"result":{"message_id":55}}`})
	id, err := b.Voice(t.Context(), "42", []byte("OggS…"), 22600*time.Millisecond, "+49 30 23125014", []bot.Button{{Text: "Delete", Press: "ask"}})
	got := <-asked
	if err != nil || id != "55" {
		t.Fatal(id, err)
	}
	for _, w := range []string{"sendVoice", `name="voice"; filename="message.ogg"`, "OggS…", "\r\n23\r\n", `[[{"text":"Delete","callback_data":"ask"}]]`, "+49 30 23125014"} {
		if !strings.Contains(got, w) {
			t.Errorf("no %q in %q", w, got)
		}
	}
	// somebody who takes no voice messages gets a file
	b, _ = server(t, map[string]string{"sendVoice": `{"ok":false,"error_code":400,"description":"Bad Request: VOICE_MESSAGES_FORBIDDEN"}`,
		"sendDocument": `{"ok":true,"result":{"message_id":56}}`})
	if id, err := b.Voice(t.Context(), "42", []byte("OggS"), time.Second, "x", nil); err != nil || id != "56" {
		t.Fatal(id, err)
	}
}

func TestRun(t *testing.T) {
	b, asked := server(t, map[string]string{"getUpdates": `{"ok":true,"result":[
	 {"update_id":10,"message":{"message_id":1,"chat":{"id":42,"type":"private"},"from":{"first_name":"Anna","last_name":"B","username":"anna"},"text":"/start X"}},
	 {"update_id":11,"message":{"message_id":2,"chat":{"id":-5,"type":"group"},"from":{"first_name":"Anna"},"text":"/start X"}},
	 {"update_id":12,"callback_query":{"id":"q1","from":{"first_name":"Anna"},"data":"heard","message":{"message_id":7,"chat":{"id":42,"type":"private"}}}},
	 {"update_id":13,"my_chat_member":{"chat":{"id":42,"type":"private"},"from":{"first_name":"Anna"},"new_chat_member":{"status":"kicked"}}}]}`})
	ctx, cancel := context.WithCancel(t.Context())
	got := make(chan bot.Event, 10)
	done := make(chan bool)
	go func() {
		b.Run(ctx, func(e bot.Event) { got <- e }, func(err error) {
			if err != nil {
				t.Error(err)
			}
		})
		close(done)
	}()
	for _, want := range []bot.Event{
		{Chat: "42", Name: "Anna B", Who: "@anna", Text: "/start X"},
		{Chat: "42", Name: "Anna", Press: "heard", Message: "7"},
		{Chat: "42", Name: "Anna", Blocked: true},
	} {
		if e := <-got; e != want {
			t.Errorf("%+v, want %+v", e, want)
		}
	}
	seen := ""
	for !strings.Contains(seen, `"offset":14`) {
		seen += <-asked
	}
	if !strings.Contains(seen, `answerCallbackQuery {"callback_query_id":"q1"}`) {
		t.Error(seen)
	}
	cancel()
	<-done
}
