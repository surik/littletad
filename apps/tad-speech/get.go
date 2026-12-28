// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// source is one state of Piper's voices: what is there now may change.
const source = "https://huggingface.co/rhasspy/piper-voices/resolve/6992629d6fdfcf57cbf19cae34e747a532a390f6"

// known is a voice that -get can get, with the SHA-256 of its files.
type known struct {
	id                 string // LANGUAGE_COUNTRY-NAME-QUALITY
	model, about, card string
}

// The recordings these voices learned from are in the public domain or under
// CC0 (README.md; dmitri's base voice: CC BY 4.0). Others there have other
// licences: look into their MODEL_CARD first, and into that of the voice they
// were made from.
var catalogue = []known{
	{"en_US-ljspeech-medium",
		"6f52a751e2349abe7a76735eb09dc1875298c77ea2342ffd2fef79ff81b87f22",
		"141d612cc0a95ed7efc1ca936b845c2364967f2e9217c5dbfcf69fc4d6c65860",
		"fbee1529c89d36b3fe76d7e9f3f832dce17f44900a52d76a9bda735654766b4d"},
	{"en_US-norman-medium",
		"b9739443232a80a59c7d18810dd856899bf16a7964725f5ab81ea49b1351cb71",
		"6c2db7f558a4a8deb9fe822583c1c5105f6c4e834dd0f9de8ad17a888ee9fe1d",
		"60eaf4d10009d1bd4a1aa555d337dae00f60421d72fee415b9139a021e7cb5d0"},
	{"de_DE-thorsten-medium",
		"fd270eb3d1ebf91d763f8a0f949b1b1bebdfefaea18c3aaf8577dd34536e064f",
		"e5bb7410dcbbcc0be6f4544f6bc66612b315ab5cb3099ec44bb46d860bc7cca9",
		"c638118fb06eb07d59e60270097c250cf2de81a037320a8a6306fec652ad13b0"},
	{"ru_RU-denis-medium",
		"879bc365cb14d1380e3f5ed6044162ccf54c99f6161871569b7f830aec3ce841",
		"5891b94580ae739a8cdc5d17591db6800333f85164d13599aca893883d99b9eb",
		"917110d5056810771fd3daea2644bbadf1341816b7631f2043b33be245903432"},
	{"ru_RU-dmitri-medium",
		"9ed9941bac7373f2ec1be36627e0e71a349a59ca5522d4363fd50701db05193a",
		"c3741c9c1558fc38e902fd80d39155c32a7d019d7d17e3a43eac66b7bd3fbe09",
		"4da875aca6642bd96f0327705e874cbbcc44bc1790ee1d08b3fc0eb266523e5d"},
}

// choose finds the voices of a list such as "de,ru" or "en_US-ljspeech-medium".
func choose(list string) ([]known, error) {
	var out []known
	for _, want := range strings.FieldsFunc(list, func(r rune) bool { return r == ',' || r == ' ' }) {
		n := len(out)
		for _, v := range catalogue {
			if (v.id == want || strings.HasPrefix(v.id, want+"_")) && !slices.Contains(out, v) {
				out = append(out, v)
			}
		}
		if len(out) == n && !slices.ContainsFunc(out, func(v known) bool { return v.id == want || strings.HasPrefix(v.id, want+"_") }) {
			return nil, fmt.Errorf("%q: en, de, ru, or the name of a voice", want)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("which voices? en, de, ru, or the name of a voice")
	}
	return out, nil
}

// get puts voices into dir; those that are there already are not loaded again.
func get(ctx context.Context, from, dir string, voices []known) error {
	for _, v := range voices {
		p := strings.Split(v.id, "-") // de_DE, thorsten, medium
		at := strings.Join([]string{from, p[0][:strings.Index(p[0], "_")], p[0], p[1], p[2], ""}, "/")
		began, loaded := time.Now(), false
		// the model last: a voice is there when its model is
		for _, f := range [][3]string{
			{at + "MODEL_CARD", v.id + ".MODEL_CARD", v.card},
			{at + v.id + ".onnx.json", v.id + ".onnx.json", v.about},
			{at + v.id + ".onnx", v.id + ".onnx", v.model},
		} {
			to := filepath.Join(dir, f[1])
			if sum, err := sumOf(to); err == nil && sum == f[2] {
				continue
			}
			var err error
			for try := range 4 {
				if try > 0 {
					slog.Warn("trying again", "file", f[1], "err", err)
					select {
					case <-time.After(time.Duration(try) * retry):
					case <-ctx.Done():
						return ctx.Err()
					}
				}
				if err = load(ctx, f[0], to, f[2]); err == nil || ctx.Err() != nil {
					break
				}
			}
			if err != nil {
				return fmt.Errorf("%s: %w", f[1], err)
			}
			loaded = true
		}
		if loaded {
			slog.Info("voice loaded", "voice", v.id, "ms", time.Since(began).Milliseconds())
		} else {
			slog.Info("voice is there", "voice", v.id)
		}
	}
	return nil
}

var retry = 2 * time.Second

func sumOf(file string) (string, error) {
	f, err := os.Open(file)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	_, err = io.Copy(h, f)
	return hex.EncodeToString(h.Sum(nil)), err
}

// load gets one file; it is there whole and as expected, or not at all.
func load(ctx context.Context, url, to, sum string) error {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s answered %s", req.URL.Host, resp.Status)
	}
	f, err := os.CreateTemp(filepath.Dir(to), ".loading-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(f, h), resp.Body); err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != sum {
		return fmt.Errorf("not the file it was: SHA-256 %s", got)
	}
	if err := f.Chmod(0o644); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), to)
}
