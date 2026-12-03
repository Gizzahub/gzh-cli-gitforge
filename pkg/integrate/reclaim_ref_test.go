// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package integrate

import (
	"strings"
	"testing"

	"github.com/gizzahub/gzh-cli-gitforge/internal/gitcmd"
)

func TestReclaimPinnedRefRemovesOnlyTheLandedRemoteTaskAndCanRetry(t *testing.T) {
	fx := runFixture(t, "dev/**")
	const task = "refs/heads/dev/actor/feat/task"
	const landing = "refs/heads/develop"
	commit := gitOutput(t, fx.Worktree, "rev-parse", "HEAD")
	runGit(t, fx.Worktree, "push", "origin", "HEAD:"+landing)
	runGit(t, fx.Worktree, "config", "push.followTags", "true")
	runGit(t, fx.Worktree, "tag", "-a", "local-only", "-m", "must remain local", commit)
	request := PinnedRefReclaim{
		RepoPath: fx.Worktree, Endpoint: fx.Origin, TaskRef: task, LandingRef: landing, Expected: commit,
	}
	for attempt := 1; attempt <= 2; attempt++ {
		if err := ReclaimPinnedRef(t.Context(), gitcmd.NewExecutor(), request); err != nil {
			t.Fatalf("attempt %d: %v", attempt, err)
		}
	}
	if refExists(t, fx.Origin, task) || refExists(t, fx.Origin, "refs/tags/local-only") {
		t.Fatal("remote task or unexpected tag is present")
	}
	assertRef(t, fx.Clone, task)
	if got := gitOutput(t, fx.Origin, "rev-parse", landing); got != commit {
		t.Fatalf("landing moved to %s", got)
	}
}

func TestReclaimPinnedRefPreservesUnlandedMovedAndDefaultBranches(t *testing.T) {
	for _, tc := range []struct {
		name string
		want string
	}{
		{"unlanded", "does not contain"},
		{"moved", "remote task ref moved"},
		{"default", "refusing to reclaim the remote default branch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx := runFixture(t, "dev/**")
			const task = "refs/heads/dev/actor/feat/task"
			const landing = "refs/heads/develop"
			commit := gitOutput(t, fx.Worktree, "rev-parse", "HEAD")
			if tc.name != "unlanded" {
				runGit(t, fx.Worktree, "push", "origin", "HEAD:"+landing)
			}
			switch tc.name {
			case "moved":
				runGit(t, fx.Worktree, "commit", "--allow-empty", "-m", "new task work")
				runGit(t, fx.Worktree, "push", "origin", "HEAD:"+task)
			case "default":
				runGit(t, fx.Origin, "symbolic-ref", "HEAD", task)
			}
			tip := gitOutput(t, fx.Origin, "rev-parse", task)
			request := PinnedRefReclaim{
				RepoPath: fx.Worktree, Endpoint: fx.Origin, TaskRef: task, LandingRef: landing, Expected: commit,
			}
			if err := ReclaimPinnedRef(t.Context(), gitcmd.NewExecutor(), request); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
			if got := gitOutput(t, fx.Origin, "rev-parse", task); got != tip {
				t.Fatalf("remote task ref moved to %s", got)
			}
		})
	}
}
