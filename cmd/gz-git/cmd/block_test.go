// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

//go:build !windows

package cmd

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/spf13/cobra"

	"github.com/gizzahub/gzh-cli-gitforge/pkg/cliutil"
	"github.com/gizzahub/gzh-cli-gitforge/pkg/config"
	"github.com/gizzahub/gzh-cli-gitforge/pkg/fetchblock"
)

func TestBlockRequiresCommandAfterDash(t *testing.T) {
	isolateConfigHome(t)
	for _, args := range [][]string{{}, {"--"}, {"true"}, {"x", "--", "true"}} {
		// A flag set keeps the position of '--' from its previous parse, so
		// each case needs a new command.
		cmd := &cobra.Command{Use: "block", Args: blockCmd.Args, RunE: runBlock, SilenceErrors: true, SilenceUsage: true}
		cmd.SetArgs(args)
		if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "'--'") {
			t.Errorf("%v: err = %v, want the usage", args, err)
		}
	}
}

func TestBlockEndsWithItsCommand(t *testing.T) {
	isolateConfigHome(t)
	root := fullCommandTree()
	t.Cleanup(func() { root.SetArgs(nil) })
	paths, err := config.NewPaths()
	if err != nil {
		t.Fatal(err)
	}
	blocks := filepath.Join(paths.StateDir, "blocks")

	tests := []struct {
		name string
		args []string
		want int
	}{
		// The first case also proves that the state exists while the command runs.
		{"success", []string{"sh", "-c", `test -f "$0/$` + fetchblock.EnvVar + `/block.json"`, blocks}, 0},
		{"failure", []string{"sh", "-c", "exit 7"}, 7},
		{"killed", []string{"sh", "-c", "kill -TERM $$"}, 128 + int(syscall.SIGTERM)},
		{"not found", []string{"gz-git-no-such-command"}, 127},
		{"not executable", []string{t.TempDir()}, 126},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root.SetArgs(append([]string{"block", "--"}, tt.args...))
			err := executeCommand(root)
			if got := cliutil.ExitCodeForError(err); got != tt.want {
				t.Errorf("exit code = %d (%v), want %d", got, err, tt.want)
			}
			// Only a command that ran has reported its own failure.
			var exitErr *cliutil.ExitError
			if errors.As(err, &exitErr) && (exitErr.Err == nil) != (tt.want != 126 && tt.want != 127) {
				t.Errorf("wrapped error = %v", exitErr.Err)
			}
			entries, err := os.ReadDir(blocks)
			if err != nil || len(entries) != 0 {
				t.Errorf("state left behind: %v, %v", entries, err)
			}
		})
	}
}
