// Copyright (c) 2025 Gizzahub
// SPDX-License-Identifier: MIT

package cliutil

import (
	"strings"
	"testing"
)

func TestRenamedStrategyText(t *testing.T) {
	for _, value := range []string{"clone", "Clone"} {
		got := renamedStrategyText(value, "/work/.gz-git.yaml")
		for _, want := range []string{value, "/work/.gz-git.yaml", "reclone"} {
			if !strings.Contains(got, want) {
				t.Errorf("renamedStrategyText(%q) = %q, want it to contain %q", value, got, want)
			}
		}
	}
	for _, value := range []string{"", "reclone", "pull", "reset"} {
		if got := renamedStrategyText(value, "--strategy"); got != "" {
			t.Errorf("renamedStrategyText(%q) = %q, want no notice", value, got)
		}
	}
}
