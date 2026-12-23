// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package cmd

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// interruptSelf stops a running watch the way Ctrl+C does.
func interruptSelf(t *testing.T) {
	t.Helper()
	self, err := os.FindProcess(os.Getpid())
	if err != nil {
		t.Errorf("find own process: %v", err)
		return
	}
	if err := self.Signal(os.Interrupt); err != nil {
		t.Errorf("interrupt own process: %v", err)
	}
}

// stubConfirmation replaces the terminal check and feeds answer to the prompt.
func stubConfirmation(t *testing.T, answer string, interactive func() bool) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "answer")
	if err := os.WriteFile(path, []byte(answer), 0o600); err != nil {
		t.Fatal(err)
	}
	stdin, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	prevInteractive, prevStdin := stdinIsInteractive, os.Stdin
	stdinIsInteractive, os.Stdin = interactive, stdin
	t.Cleanup(func() {
		stdinIsInteractive, os.Stdin = prevInteractive, prevStdin
		if err := stdin.Close(); err != nil {
			t.Errorf("close stdin: %v", err)
		}
	})
}

// A yes covers the files that were listed, not the ones a later cycle finds.
func TestCleanWatchConfirmsEveryDeletion(t *testing.T) {
	resetMachineCommandState(t)
	parent := setupBulkParent(t)
	first := filepath.Join(parent, "r1", "first.txt")
	second := filepath.Join(parent, "r1", "second.txt")
	if err := os.WriteFile(first, []byte("delete"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(parent)

	// One "y", then end of input, which counts as no. The terminal is checked
	// once at the start and once per prompt, so on the fourth check the second
	// file has already survived one full cycle.
	checks := 0
	stubConfirmation(t, "y\n", func() bool {
		checks++
		if checks == 4 {
			interruptSelf(t)
		}
		return true
	})
	// Ends a watch that never asks, so the assertions below report it.
	timeout := time.AfterFunc(20*time.Second, func() { interruptSelf(t) })
	defer timeout.Stop()

	created := make(chan error, 1)
	go func() {
		deadline := time.Now().Add(20 * time.Second)
		for {
			if _, err := os.Stat(first); errors.Is(err, os.ErrNotExist) {
				created <- os.WriteFile(second, []byte("keep"), 0o600)
				return
			}
			if time.Now().After(deadline) {
				created <- errors.New("the confirmed file was never deleted")
				return
			}
			time.Sleep(time.Millisecond)
		}
	}()

	out, err := runMachineCommand(t, "clean --force --watch --interval 20ms DIR", parent, "json", false)
	if err != nil {
		t.Errorf("watch failed: %v", err)
	}
	if err := <-created; err != nil {
		t.Fatal(err)
	}
	if _, statErr := os.Stat(second); statErr != nil {
		t.Errorf("a file nobody confirmed is gone: %v", statErr)
	}

	decoder := json.NewDecoder(strings.NewReader(out))
	total := map[string]int{}
	for {
		var document struct {
			Summary map[string]int `json:"summary"`
		}
		if err := decoder.Decode(&document); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			t.Fatalf("stdout is not one document per cycle: %v\n%s", err, out)
		}
		for status, count := range document.Summary {
			total[status] += count
		}
	}
	if total["cleaned"] != 1 || total["would-clean"] == 0 {
		t.Errorf("summary over all cycles = %v, want one cleaned and the declined cycles as would-clean", total)
	}
}

// A watch that can never be confirmed must refuse at the start, even while
// there is nothing to delete yet.
func TestCleanWatchRefusesWithoutTerminal(t *testing.T) {
	for _, untracked := range []bool{true, false} {
		resetMachineCommandState(t)
		parent := setupBulkParent(t)
		file := filepath.Join(parent, "r1", "untracked.txt")
		if untracked {
			if err := os.WriteFile(file, []byte("keep"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		t.Chdir(parent)
		stubConfirmation(t, "y\n", func() bool { return false })
		timeout := time.AfterFunc(20*time.Second, func() { interruptSelf(t) })

		_, err := runMachineCommand(t, "clean --force --watch DIR", parent, "json", false)
		timeout.Stop()
		if !errors.Is(err, errUnconfirmedDeletion) {
			t.Errorf("untracked=%t: error = %v, want %v", untracked, err, errUnconfirmedDeletion)
		}
		if _, statErr := os.Stat(file); untracked && statErr != nil {
			t.Errorf("untracked file is gone: %v", statErr)
		}
	}
}
