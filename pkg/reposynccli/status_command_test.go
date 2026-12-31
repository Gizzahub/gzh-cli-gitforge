// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package reposynccli

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gizzahub/gzh-cli-gitforge/pkg/fetchblock"
)

// The TUI itself needs a terminal, so this checks what the status command hands
// to the health check: without a history, every repository is fetched.
func TestBlockFetchIsNotReusedByTUI(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("AppData", filepath.Join(home, "AppData"))

	block, err := fetchblock.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = block.End() })
	name, id, _ := strings.Cut(block.Env(), "=")
	t.Setenv(name, id)

	repo := t.TempDir()
	if err := block.RecordFetch(repo, time.Now()); err != nil {
		t.Fatal(err)
	}

	history := statusFetchHistory(&StatusOptions{})
	if history == nil {
		t.Fatal("text output got no history inside a block")
	}
	if _, ok := history.FetchedAt(repo); !ok {
		t.Fatal("text output does not see the recorded fetch")
	}
	if got := statusFetchHistory(&StatusOptions{UseTUI: true}); got != nil {
		t.Errorf("--tui got a history: %v", got)
	}
}
