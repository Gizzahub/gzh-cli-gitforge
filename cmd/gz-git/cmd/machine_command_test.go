// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type machineCommand struct {
	name string
	run  func(dir, format string) error
}

func machineCommands() []machineCommand {
	flags := func(format string) BulkCommandFlags {
		return BulkCommandFlags{Depth: 1, Parallel: 2, Format: format}
	}
	return []machineCommand{
		{"clean --force", func(dir, format string) error {
			cleanFlags, cleanForce, cleanYes = flags(format), true, false
			return runClean(cleanCmd, []string{dir})
		}},
		{"handoff check", func(dir, format string) error {
			handoffCheckFlags = flags(format)
			return runHandoffCheck(handoffCheckCmd, []string{dir})
		}},
		{"handoff start", func(dir, format string) error {
			handoffStartFlags = flags(format)
			handoffStartFlags.DryRun = true
			return runHandoffStart(handoffStartCmd, []string{dir})
		}},
		{"handoff end", func(dir, format string) error {
			handoffEndFlags = flags(format)
			handoffEndFlags.DryRun = true
			return runHandoffEnd(handoffEndCmd, []string{dir})
		}},
		{"worktree list", func(dir, format string) error {
			worktreeListFlags = flags(format)
			return runWorktreeList(worktreeListCmd, []string{dir})
		}},
	}
}

func resetMachineCommandState(t *testing.T) {
	t.Helper()
	isolateHandoffConfig(t)
	resetHandoffFlagState(t)
	prevClean, prevForce, prevYes, prevList := cleanFlags, cleanForce, cleanYes, worktreeListFlags
	t.Cleanup(func() {
		cleanFlags, cleanForce, cleanYes, worktreeListFlags = prevClean, prevForce, prevYes, prevList
	})
}

// A script that asked for a machine format must always receive one document,
// with and without --quiet, whether or not there was anything to act on. The
// exit status is the command's own verdict and is not checked here.
func TestMachineFormatAlwaysWritesOneDocument(t *testing.T) {
	for _, command := range machineCommands() {
		for _, where := range []string{"one repository", "no repositories"} {
			for _, silent := range []bool{false, true} {
				name := command.name + "/" + where
				if silent {
					name += "/quiet"
				}
				t.Run(name, func(t *testing.T) {
					resetMachineCommandState(t)
					quiet = silent
					dir := t.TempDir()
					if where == "one repository" {
						dir = setupBulkParent(t)
					}

					var err error
					out := captureStdout(t, func() { err = command.run(dir, "json") })
					var document map[string]any
					if jsonErr := json.Unmarshal([]byte(out), &document); jsonErr != nil {
						t.Errorf("json output is not one document: %v (command error: %v)\n%s", jsonErr, err, out)
					}

					out = strings.TrimSpace(captureStdout(t, func() { err = command.run(dir, "llm") }))
					if out == "" {
						t.Errorf("llm output is empty (command error: %v)", err)
					}
					for _, other := range []string{"{", "Nothing to clean", "No repositories found"} {
						if strings.HasPrefix(out, other) {
							t.Errorf("llm output is not in the llm format:\n%s", out)
						}
					}
				})
			}
		}
	}
}

// Without --yes a non-interactive clean must refuse, leave the files alone and
// keep its text preview out of the machine output.
func TestCleanMachineFormatStillNeedsConfirmation(t *testing.T) {
	resetMachineCommandState(t)
	parent := setupBulkParent(t)
	untracked := filepath.Join(parent, "r1", "untracked.txt")
	if err := os.WriteFile(untracked, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	stdin, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	prevStdin := os.Stdin
	os.Stdin = stdin
	t.Cleanup(func() {
		os.Stdin = prevStdin
		if err := stdin.Close(); err != nil {
			t.Errorf("close stdin: %v", err)
		}
	})

	cleanFlags = BulkCommandFlags{Depth: 1, Parallel: 2, Format: "json"}
	cleanForce, cleanYes = true, false
	out := captureStdout(t, func() { err = runClean(cleanCmd, []string{parent}) })
	if err == nil {
		t.Error("clean ran without confirmation; want an error")
	}
	if out != "" {
		t.Errorf("stdout = %q, want nothing", out)
	}
	if _, statErr := os.Stat(untracked); statErr != nil {
		t.Errorf("untracked file is gone: %v", statErr)
	}
}
