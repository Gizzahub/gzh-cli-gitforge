// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package integrate

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/gizzahub/gzh-cli-gitforge/internal/gitcmd"
)

func TestRunExpiredPushDeadlineLeavesRemoteUntouched(t *testing.T) {
	t.Parallel()
	fx := runFixture(t, "")
	before := gitOutput(t, fx.Origin, "rev-parse", "refs/heads/main")
	report, err := Run(context.Background(), gitcmd.NewExecutor(), RunOptions{
		CheckOptions: CheckOptions{
			RepoPath: fx.Worktree, Branch: "dev/actor/feat/task", Target: "main", ExpectTarget: before,
		},
		Execution:    outcomeExecution(t, fx.Worktree, "expired-write"),
		PushDeadline: time.Now().Add(-time.Second),
	})
	if !errors.Is(err, context.DeadlineExceeded) || report != nil {
		t.Fatalf("expired run: report = %+v, error = %v", report, err)
	}
	if head := gitOutput(t, fx.Origin, "rev-parse", "refs/heads/main"); head != before {
		t.Fatalf("target moved from %s to %s", before, head)
	}
}

func TestConfirmTimedOutPushRequiresExactRemoteCandidate(t *testing.T) {
	t.Parallel()
	fx := runFixture(t, "")
	source := gitOutput(t, fx.Worktree, "rev-parse", "HEAD")
	repo := newGitRepo(gitcmd.NewExecutor(), fx.Worktree)
	ctx := context.Background()
	if err := confirmTimedOutPush(ctx, repo, fx.Origin, source, "main", context.DeadlineExceeded); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("unconfirmed push error = %v", err)
	}
	runGit(t, fx.Worktree, "push", "origin", source+":refs/heads/main")
	if err := confirmTimedOutPush(ctx, repo, fx.Origin, source, "main", context.DeadlineExceeded); err != nil {
		t.Fatalf("landed push was not recovered: %v", err)
	}
}
