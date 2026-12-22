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

// runMachineCommand runs line through the real argument parser and returns what
// it wrote to stdout. It restores every flag it set, because the commands keep
// their flag values in package variables.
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
	defer func() {
		rootCmd.SetArgs(nil)
		findMachineCommand(t, line).Flags().Visit(func(flag *pflag.Flag) {
			var err error
			if list, ok := flag.Value.(pflag.SliceValue); ok {
				err = list.Replace(nil)
			} else {
				err = flag.Value.Set(flag.DefValue)
			}
			if err != nil {
				t.Errorf("reset --%s: %v", flag.Name, err)
			}
			flag.Changed = false
		})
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
					for text := range strings.Lines(out) {
						if strings.TrimSpace(text) != "" && !strings.HasPrefix(text, " ") && !llmTopLevel.MatchString(text) {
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
