// Copyright (c) 2027 Gizzahub
// SPDX-License-Identifier: MIT

package workspacecli

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A rejected push must fail the command, and only after every other repository
// was pushed. A push that is skipped is not a failure.
func TestSyncReportsFailedPush(t *testing.T) {
	gitIn := func(dir string, args ...string) string {
		t.Helper()
		args = append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.invalid"}, args...)
		output, err := exec.CommandContext(t.Context(), "git", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, output)
		}
		return strings.TrimSpace(string(output))
	}
	commit := func(dir string) { gitIn(dir, "commit", "-q", "--allow-empty", "-m", "local") }

	for _, tc := range []struct {
		name    string
		prepare func(t *testing.T, repo, origin string)
		wantErr string
	}{
		{name: "pushed", prepare: func(_ *testing.T, repo, _ string) { commit(repo) }},
		{
			name: "rejected",
			prepare: func(t *testing.T, repo, origin string) {
				t.Helper()
				commit(repo)
				hooks := filepath.Join(origin, "hooks")
				if err := os.MkdirAll(hooks, 0o750); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(hooks, "pre-receive"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil { //nolint:gosec // a hook must be executable
					t.Fatal(err)
				}
			},
			wantErr: "1 of 2 repositories failed to push",
		},
		{name: "no remote tracking branch", prepare: func(_ *testing.T, repo, _ string) { gitIn(repo, "checkout", "-q", "-b", "topic") }},
		{name: "detached HEAD", prepare: func(_ *testing.T, repo, _ string) { gitIn(repo, "checkout", "-q", "--detach") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			origins, root := t.TempDir(), t.TempDir()
			body := "strategy: fetch\nworkspaces:\n"
			for _, name := range []string{"a", "b"} {
				origin := filepath.Join(origins, name)
				gitIn(origins, "clone", "-q", "--bare", originWithConfig(t, ""), origin)
				gitIn(root, "clone", "-q", origin, name)
				body += fmt.Sprintf("  %s:\n    path: %s\n    url: %q\n", name, name, origin)
			}
			writeSyncKindConfig(t, root, body)
			tc.prepare(t, filepath.Join(root, "a"), filepath.Join(origins, "a"))
			commit(filepath.Join(root, "b"))

			output, err := runSyncForExit(t, root, "--push")

			if tc.wantErr == "" && err != nil {
				t.Errorf("sync: %v\n%s", err, output)
			}
			if tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Errorf("sync error = %v, want it to contain %q\n%s", err, tc.wantErr, output)
			}
			got := gitIn(filepath.Join(origins, "b"), "rev-parse", "HEAD")
			if want := gitIn(filepath.Join(root, "b"), "rev-parse", "HEAD"); got != want {
				t.Errorf("origin of b is at %s, want %s\n%s", got, want, output)
			}
		})
	}
}

// Nothing to push is no failure in a clone without commits either, and a lookup
// that was cut short does not tell that a branch has no remote.
func TestPushOneRepoLookups(t *testing.T) {
	empty := t.TempDir()
	if output, err := exec.CommandContext(t.Context(), "git", "init", "-q", empty).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, output)
	}
	if got := pushOneRepo(t.Context(), pushTarget{Path: empty}); got.Error != nil || got.Pushed || !strings.Contains(got.Message, "no commits") {
		t.Errorf("push of a repository without commits = %+v, want it skipped", got)
	}

	lookup := []string{"show-ref", "--verify", "--quiet", "refs/remotes/origin/main"}
	if !gitFindsNone(t.Context(), empty, lookup...) {
		t.Error("a missing ref was not reported as missing")
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if gitFindsNone(canceled, empty, lookup...) {
		t.Error("a canceled lookup was reported as a missing ref")
	}
	if gitFindsNone(t.Context(), filepath.Join(empty, "missing"), lookup...) {
		t.Error("a failed lookup was reported as a missing ref")
	}
}
