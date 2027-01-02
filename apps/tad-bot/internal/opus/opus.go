// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

// Package opus makes voice messages of recordings, with the program opusenc
// of opus-tools.
package opus

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os/exec"
)

// Encode reads a WAV file and returns it as Ogg with Opus, mono, some 3 KB a
// second: what messaging services show as a voice message.
func Encode(ctx context.Context, program string, wav io.Reader) ([]byte, error) {
	cmd := exec.CommandContext(ctx, program, "--quiet", "--speech", "--downmix-mono", "--bitrate", "24", "--comp", "5", "-", "-")
	var out, said bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = wav, &out, &said
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("opusenc: %w: %.300s", err, bytes.TrimSpace(said.Bytes()))
	}
	if !bytes.HasPrefix(out.Bytes(), []byte("OggS")) {
		return nil, fmt.Errorf("opusenc made no voice message: %.300s", bytes.TrimSpace(said.Bytes()))
	}
	return out.Bytes(), nil
}
