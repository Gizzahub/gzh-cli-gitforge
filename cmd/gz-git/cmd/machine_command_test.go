// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package cmd

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// bulkFormatUsage identifies the commands that register the shared bulk --format.
const bulkFormatUsage = "output format: default, compact, json, llm"

// machineCommands lists one safe invocation of every bulk command. DIR stands
// for the scanned directory. TestMachineCommandTableIsComplete fails when a
// command registers the bulk --format and is missing here.
var machineCommands = []string{
	"clean --force DIR",
	"cleanup branch --merged DIR",
	"clone --dry-run --url https://example.invalid/group/repo.git DIR",
	"commit DIR",
	"diff DIR",
	"exec DIR -- git --version",
	"fetch DIR",
	"handoff check DIR",
	"handoff end --dry-run DIR",
	"handoff start --dry-run DIR",
	"info DIR",
	"pull DIR",
	"push DIR",
	"stash apply DIR",
	"stash list DIR",
	"stash pop DIR",
	"stash save DIR",
	"status DIR",
	"switch main DIR",
	"tag create v0.0.1 DIR",
	"tag list DIR",
	"tag push --all DIR",
	"tag push v0.0.1 DIR",
	"tag status DIR",
	"update DIR",
	"worktree list DIR",
}

// notOneDocument names the commands the table leaves out, with the reason.
var notOneDocument = map[string]string{
	"pr create": "talks to a forge and prints the created request as text",
	"watch":     "streams one record per change until it is stopped",
}

func findMachineCommand(t *testing.T, line string) *cobra.Command {
	t.Helper()
	command, _, err := rootCmd.Find(strings.Fields(line))
	if err != nil {
		t.Fatalf("find %q: %v", line, err)
	}
	return command
}

// resetFlags puts every flag of command back to its default. The commands keep
// flag values in package variables, which other tests also assign directly.
func resetFlags(t *testing.T, command *cobra.Command) {
	t.Helper()
	reset := func(flag *pflag.Flag) {
		var err error
		if list, ok := flag.Value.(pflag.SliceValue); ok && flag.DefValue == "[]" {
			err = list.Replace(nil)
		} else {
			err = flag.Value.Set(flag.DefValue)
		}
		if err != nil {
			t.Errorf("reset --%s: %v", flag.Name, err)
		}
		flag.Changed = false
	}
	command.InheritedFlags().VisitAll(reset)
	command.Flags().VisitAll(reset)
}

// runMachineCommand runs line through the real argument parser, starting from
// default flags, and returns what it wrote to stdout.
func runMachineCommand(t *testing.T, line, dir, format string, silent bool) (string, error) {
	t.Helper()
	var args []string
	for _, arg := range strings.Fields(line) {
		if arg != "DIR" {
			args = append(args, arg)
			continue
		}
		args = append(args, "--format", format)
		if silent {
			args = append(args, "--quiet")
		}
		args = append(args, dir)
	}
	command := findMachineCommand(t, line)
	resetFlags(t, command)
	defer func() {
		rootCmd.SetArgs(nil)
		resetFlags(t, command)
	}()

	setCommandGroups(rootCmd)
	rootCmd.SetArgs(args)
	var err error
	out := captureStdout(t, func() { err = executeCommand(rootCmd) })
	return out, err
}

func TestMachineCommandTableIsComplete(t *testing.T) {
	listed := map[*cobra.Command]bool{}
	for _, line := range machineCommands {
		listed[findMachineCommand(t, line)] = true
	}
	var walk func(*cobra.Command)
	walk = func(command *cobra.Command) {
		for _, child := range command.Commands() {
			walk(child)
		}
		flag := command.Flags().Lookup("format")
		if flag == nil || flag.Usage != bulkFormatUsage {
			return
		}
		name := strings.TrimPrefix(command.CommandPath(), rootCmd.Name()+" ")
		if _, excluded := notOneDocument[name]; !excluded && !listed[command] {
			t.Errorf("%q takes the bulk --format but is not in machineCommands", name)
		}
	}
	walk(rootCmd)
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

// llmTopLevel matches an unindented line of the llm format: an upper-case key.
var llmTopLevel = regexp.MustCompile(`^[A-Z][A-Z0-9_]*:`)

// addMultiLineValues records each line of the multi-line strings in value. The
// llm formatter writes those lines without indentation.
func addMultiLineValues(value any, lines map[string]bool) {
	switch value := value.(type) {
	case map[string]any:
		for _, child := range value {
			addMultiLineValues(child, lines)
		}
	case []any:
		for _, child := range value {
			addMultiLineValues(child, lines)
		}
	case string:
		if strings.Contains(value, "\n") {
			for _, line := range strings.Split(value, "\n") {
				lines[line] = true
			}
		}
	}
}

// A script that asked for a machine format must always receive one document and
// nothing else, with and without --quiet, whether or not there was anything to
// act on. The exit status is the command's own verdict and is not checked here.
func TestMachineFormatAlwaysWritesOneDocument(t *testing.T) {
	for _, line := range machineCommands {
		for _, where := range []string{"one repository", "no repositories"} {
			t.Run(line+"/"+where, func(t *testing.T) {
				resetMachineCommandState(t)
				dir := t.TempDir()
				if where == "one repository" {
					dir = setupBulkParent(t)
				}
				// A command that ignored DIR must not reach this repository.
				t.Chdir(dir)

				for _, silent := range []bool{false, true} {
					out, err := runMachineCommand(t, line, dir, "json", silent)
					var document map[string]any
					if jsonErr := json.Unmarshal([]byte(out), &document); jsonErr != nil {
						t.Errorf("quiet=%t: json output is not one document: %v (command error: %v)\n%s", silent, jsonErr, err, out)
					}

					out, err = runMachineCommand(t, line, dir, "llm", silent)
					if strings.TrimSpace(out) == "" {
						t.Errorf("quiet=%t: llm output is empty (command error: %v)", silent, err)
					}
					values := map[string]bool{}
					addMultiLineValues(document, values)
					for text := range strings.Lines(out) {
						text = strings.TrimSuffix(text, "\n")
						if strings.TrimSpace(text) != "" && !strings.HasPrefix(text, " ") && !llmTopLevel.MatchString(text) && !values[text] {
							t.Errorf("quiet=%t: %q is not in the llm format:\n%s", silent, text, out)
						}
					}
				}
			})
		}
	}
}

// The watch header and footer are progress, so a machine format drops them.
func TestRunBulkWatchKeepsMachineOutputClean(t *testing.T) {
	stop := errors.New("stop")
	for format, wantHeader := range map[string]bool{"default": true, "json": false, "llm": false} {
		cfg := WatchConfig{Interval: time.Hour, Format: format, OperationName: "test", Directory: t.TempDir(), MaxDepth: 1, Parallel: 1}
		out := captureStdout(t, func() {
			if err := RunBulkWatch(cfg, func() error { return stop }); !errors.Is(err, stop) {
				t.Errorf("%s: error = %v, want %v", format, err, stop)
			}
		})
		if got := out != ""; got != wantHeader {
			t.Errorf("%s: stdout = %q, want header %t", format, out, wantHeader)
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

// Answering no at the prompt deletes nothing and still yields the document, so
// a script cannot mistake a declined run for an empty success.
func TestDeclinedConfirmationWritesPreviewDocument(t *testing.T) {
	prevInteractive, prevStdin := stdinIsInteractive, os.Stdin
	stdinIsInteractive = func() bool { return true }
	t.Cleanup(func() { stdinIsInteractive, os.Stdin = prevInteractive, prevStdin })

	for line, wantStatus := range map[string]string{
		"clean --force DIR":                   "would-clean",
		"cleanup branch --merged --force DIR": "would-cleanup",
	} {
		t.Run(line, func(t *testing.T) {
			resetMachineCommandState(t)
			parent := setupBulkParent(t)
			repo := filepath.Join(parent, "r1")
			untracked := filepath.Join(repo, "untracked.txt")
			if err := os.WriteFile(untracked, []byte("keep"), 0o600); err != nil {
				t.Fatal(err)
			}
			runGit(t, repo, "branch", "already-merged")
			t.Chdir(parent)

			answer := filepath.Join(t.TempDir(), "answer")
			if err := os.WriteFile(answer, []byte("n\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			stdin, err := os.Open(answer)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := stdin.Close(); err != nil {
					t.Errorf("close stdin: %v", err)
				}
			}()
			os.Stdin = stdin

			out, err := runMachineCommand(t, line, parent, "json", false)
			if err != nil {
				t.Errorf("declined run failed: %v", err)
			}
			var document struct {
				Summary map[string]int `json:"summary"`
			}
			if jsonErr := json.Unmarshal([]byte(out), &document); jsonErr != nil {
				t.Fatalf("stdout is not one document: %v\n%s", jsonErr, out)
			}
			if document.Summary[wantStatus] != 1 {
				t.Errorf("summary = %v, want one %s", document.Summary, wantStatus)
			}
			if _, statErr := os.Stat(untracked); statErr != nil {
				t.Errorf("untracked file is gone: %v", statErr)
			}
			runGit(t, repo, "rev-parse", "--verify", "refs/heads/already-merged")
		})
	}
}
