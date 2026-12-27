// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

package sounds

import (
	"os"
	"regexp"
	"slices"
	"testing"
)

// Prompts are what demo/make-sounds.sh makes, in every language.
func TestPrompts(t *testing.T) {
	b, err := os.ReadFile("../../../../demo/make-sounds.sh")
	if err != nil {
		t.Skip(err)
	}
	n := map[string]int{}
	for _, m := range regexp.MustCompile(`(?m)^  prompt (\w+)`).FindAllStringSubmatch(string(b), -1) {
		n[m[1]+".wav"]++
	}
	for name, langs := range n {
		if langs != 3 || !slices.Contains(Prompts, name) {
			t.Errorf("%s: in %d languages, in Prompts: %v", name, langs, slices.Contains(Prompts, name))
		}
	}
	if len(n) != len(Prompts) {
		t.Errorf("%d made, %d in Prompts", len(n), len(Prompts))
	}
}
