// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package integrate

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gizzahub/gzh-cli-gitforge/internal/gitcmd"
)

func TestPushPinnedRefChangesOnlyTarget(t *testing.T) {
	fx := runFixture(t, "dev/**")
	const ref = "refs/heads/develop"
	const task = "refs/heads/dev/actor/feat/task"
	before := gitOutput(t, fx.Origin, "rev-parse", ref)
	after := gitOutput(t, fx.Worktree, "rev-parse", "HEAD")
	branch := gitOutput(t, fx.Worktree, "symbolic-ref", "HEAD")
	worktrees := gitOutput(t, fx.Clone, "worktree", "list", "--porcelain")
	runGit(t, fx.Worktree, "config", "push.followTags", "true")
	runGit(t, fx.Worktree, "tag", "-a", "unapproved", "-m", "not part of the request", after)

	request := PinnedRefPush{RepoPath: fx.Worktree, Endpoint: fx.Origin, Ref: ref, Before: before, After: after}
	if err := PushPinnedRef(t.Context(), gitcmd.NewExecutor(), request); err != nil {
		t.Fatal(err)
	}
	if got := gitOutput(t, fx.Origin, "rev-parse", ref); got != after {
		t.Fatalf("remote target = %s, want %s", got, after)
	}
	if got := gitOutput(t, fx.Clone, "rev-parse", ref); got != before {
		t.Fatalf("local target = %s, want unchanged %s", got, before)
	}
	if got := gitOutput(t, fx.Worktree, "symbolic-ref", "HEAD"); got != branch {
		t.Fatalf("checked out branch = %s, want %s", got, branch)
	}
	if got := gitOutput(t, fx.Clone, "worktree", "list", "--porcelain"); got != worktrees {
		t.Fatal("worktree inventory changed")
	}
	assertRef(t, fx.Origin, task)
	assertRef(t, fx.Clone, task)
	if refExists(t, fx.Origin, "refs/tags/unapproved") {
		t.Fatal("unapproved tag was pushed")
	}
	if err := PushPinnedRef(t.Context(), gitcmd.NewExecutor(), request); !errors.Is(err, ErrTargetMismatch) {
		t.Fatalf("stale old commit error = %v, want ErrTargetMismatch", err)
	}
}

func TestPushPinnedRefRefusesUnboundOrNonFastForward(t *testing.T) {
	for _, name := range []string{"wrong endpoint", "multiple push URLs", "non-fast-forward"} {
		t.Run(name, func(t *testing.T) {
			fx := runFixture(t, "")
			const ref = "refs/heads/develop"
			before := gitOutput(t, fx.Origin, "rev-parse", ref)
			after := gitOutput(t, fx.Worktree, "rev-parse", "HEAD")
			request := PinnedRefPush{RepoPath: fx.Worktree, Endpoint: fx.Origin, Ref: ref, Before: before, After: after}
			var want string
			switch name {
			case "wrong endpoint":
				request.Endpoint = filepath.Join(t.TempDir(), "other.git")
				want = "does not match the provisioned endpoint"
			case "multiple push URLs":
				runGit(t, fx.Worktree, "remote", "set-url", "--add", "--push", "origin", fx.Origin)
				runGit(t, fx.Worktree, "remote", "set-url", "--add", "--push", "origin", filepath.Join(t.TempDir(), "other.git"))
				want = "ambiguous push endpoint"
			case "non-fast-forward":
				request.Before, request.After = after, before
				want = "not a fast-forward"
			}
			if err := PushPinnedRef(t.Context(), gitcmd.NewExecutor(), request); err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("error = %v, want %q", err, want)
			}
			if got := gitOutput(t, fx.Origin, "rev-parse", ref); got != before {
				t.Fatalf("remote target moved to %s", got)
			}
		})
	}
}
