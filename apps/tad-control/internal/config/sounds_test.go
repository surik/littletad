// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

package config

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// Every place a scenario names files in is found; two accounts with the same
// scenario count once.
func TestSounds(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "menu.json"), []byte(`{"start":"main","blocks":{
	  "main":{"type":"menu","name":"Main menu","prompt":{"files":["menu.wav"]},"invalid":{"files":["wrong.wav"]},"options":[{"keys":"1","next":"room"}]},
	  "room":{"type":"conference","announce":["joined.wav","${called}.wav"]},
	  "op":{"type":"dial","play_to_callee":["wrong.wav"]}}}`), 0o644)
	p := filepath.Join(dir, "accounts.json")
	os.WriteFile(p, []byte(`{"nodes":{"n":{"accounts":[
	  {"account":"a","user":"a","domain":"d","scenario":"menu.json"},
	  {"account":"b","user":"b","domain":"d","lines":[{"line":"x","any":true,"scenario":"menu.json"}]},
	  {"account":"c","user":"c","domain":"d","scenario":{"start":"m","blocks":{"m":{"type":"message","files":["hi.wav"]}}}}]}}}`), 0o600)
	f, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{
		"menu.wav":   {"menu: Main menu"},
		"wrong.wav":  {"menu: Main menu", "menu: op"},
		"joined.wav": {"menu: room"},
		"hi.wav":     {"account c: m"},
	}
	if got := f.Sounds(nil); !reflect.DeepEqual(got, want) {
		t.Errorf("%v", got)
	}
}
