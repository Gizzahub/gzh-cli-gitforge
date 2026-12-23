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
	"sync/atomic"
	"testing"
	"time"

	"github.com/gizzahub/gzh-cli-gitforge/pkg/cliutil"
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

// stubPipe makes stdin a pipe that blocks until the test writes to it.
func stubPipe(t *testing.T, interactive func(answers *os.File) bool) *os.File {
	t.Helper()
	stdin, answers, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	prevInteractive, prevStdin := stdinIsInteractive, os.Stdin
	stdinIsInteractive, os.Stdin = func() bool { return interactive(answers) }, stdin
	t.Cleanup(func() {
		stdinIsInteractive, os.Stdin = prevInteractive, prevStdin
		_ = answers.Close()
		_ = stdin.Close()
	})
	return answers
}

// An interrupt must end the watch while the question is open, although nobody
// answers it.
func TestCleanWatchStopsAtPrompt(t *testing.T) {
	resetMachineCommandState(t)
	parent := setupBulkParent(t)
	file := filepath.Join(parent, "r1", "untracked.txt")
	if err := os.WriteFile(file, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(parent)

	checks := 0
	answers := stubPipe(t, func(*os.File) bool {
		checks++
		if checks == 2 {
			interruptSelf(t)
		}
		return true
	})
	var stuck atomic.Bool
	timeout := time.AfterFunc(20*time.Second, func() {
		stuck.Store(true)
		_ = answers.Close()
	})
	defer timeout.Stop()

	if _, err := runMachineCommand(t, "clean --force --watch --interval 1h DIR", parent, "json", false); err != nil {
		t.Errorf("interrupted watch failed: %v", err)
	}
	if stuck.Load() {
		t.Error("the interrupt did not end the open question")
	}
	if _, statErr := os.Stat(file); statErr != nil {
		t.Errorf("untracked file is gone: %v", statErr)
	}
}

// A file that appears while the question is open was not part of the question,
// so the repository is left alone.
func TestCleanKeepsFilesThatWereNotConfirmed(t *testing.T) {
	resetMachineCommandState(t)
	parent := setupBulkParent(t)
	first := filepath.Join(parent, "r1", "first.txt")
	second := filepath.Join(parent, "r1", "second.txt")
	if err := os.WriteFile(first, []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(parent)

	stubPipe(t, func(answers *os.File) bool {
		if err := os.WriteFile(second, []byte("2"), 0o600); err != nil {
			t.Error(err)
		}
		if _, err := answers.WriteString("y\n"); err != nil {
			t.Error(err)
		}
		return true
	})
	out, err := runMachineCommand(t, "clean --force DIR", parent, "json", false)
	var exit *cliutil.ExitError
	if !errors.As(err, &exit) || !strings.Contains(out, "confirmed") {
		t.Errorf("error = %v, want a partial failure with the reason:\n%s", err, out)
	}
	for _, file := range []string{first, second} {
		if _, err := os.Stat(file); err != nil {
			t.Errorf("file is gone without a valid confirmation: %v", err)
		}
	}
}

// The question names a directory only, but a yes covers just what was in it.
func TestCleanKeepsDirectoryThatChanged(t *testing.T) {
	for _, tc := range []struct {
		flags     string
		added     string
		wantClean bool
	}{
		{"--dirs", "build/sub/late.txt", false},
		{"--dirs --ignored", "build/late.log", false},
		{"--dirs --only-ignored", "cache/late.txt", false},
		{"--dirs --ignored --exclude-pattern *.log", "build/late.txt", false},
		{"--dirs", "", true},
		{"--dirs --ignored", "", true},
		{"--dirs --only-ignored", "", true},
		{"--dirs --ignored --exclude-pattern *.log", "", true},
	} {
		t.Run(tc.flags+" "+tc.added, func(t *testing.T) {
			resetMachineCommandState(t)
			parent := setupBulkParent(t)
			repo := filepath.Join(parent, "r1")
			write := func(name string) {
				path := filepath.Join(repo, filepath.FromSlash(name))
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Error(err)
				}
				if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
					t.Error(err)
				}
			}
			if err := os.WriteFile(filepath.Join(repo, ".gitignore"), []byte("cache/\n*.log\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			runGit(t, repo, "add", ".gitignore")
			runGit(t, repo, "commit", "-m", "ignore")
			write("build/sub/first.txt")
			write("cache/first.txt")
			t.Chdir(parent)

			stubPipe(t, func(answers *os.File) bool {
				if tc.added != "" {
					write(tc.added)
				}
				if _, err := answers.WriteString("y\n"); err != nil {
					t.Error(err)
				}
				return true
			})
			out, err := runMachineCommand(t, "clean --force "+tc.flags+" DIR", parent, "json", false)
			if tc.wantClean {
				if err != nil || !strings.Contains(out, `"cleaned"`) {
					t.Errorf("unchanged directory was not cleaned: %v\n%s", err, out)
				}
				return
			}
			var exit *cliutil.ExitError
			if !errors.As(err, &exit) || !strings.Contains(out, "confirmed") {
				t.Errorf("error = %v, want a partial failure with the reason:\n%s", err, out)
			}
			for _, name := range []string{"build/sub/first.txt", "cache/first.txt", tc.added} {
				if _, err := os.Stat(filepath.Join(repo, filepath.FromSlash(name))); err != nil {
					t.Errorf("file is gone without a valid confirmation: %v", err)
				}
			}
		})
	}
}

// A repository that could not be read is not one with nothing to clean.
func TestCleanTextReportsUnreadableRepository(t *testing.T) {
	resetMachineCommandState(t)
	parent := setupBulkParent(t)
	if err := os.WriteFile(filepath.Join(parent, "r1", ".git", "config"), []byte("[broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(parent)
	out, err := runMachineCommand(t, "clean --force DIR", parent, "default", false)
	var exit *cliutil.ExitError
	if !errors.As(err, &exit) || !strings.Contains(out, "failed") {
		t.Errorf("error = %v, want a partial failure naming the repository:\n%s", err, out)
	}
}
