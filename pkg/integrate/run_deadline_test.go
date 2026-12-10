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

func TestTimedOutPushReconcilesDurableIntent(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		landed bool
	}{
		{name: "remote did not land"},
		{name: "remote landed without acknowledgement", landed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx := runFixture(t, "")
			ctx := context.Background()
			exec := gitcmd.NewExecutor()
			execution := outcomeExecution(t, fx.Worktree, "timed-out-write")
			common := gitOutput(t, fx.Worktree, "rev-parse", "--path-format=absolute", "--git-common-dir")
			before := gitOutput(t, fx.Origin, "rev-parse", "refs/heads/develop")
			opts := RunOptions{
				CheckOptions: CheckOptions{
					RepoPath: fx.Worktree, Branch: "dev/actor/feat/task", Target: "develop",
					ExpectSource: execution.ExpectSource, ExpectTarget: before,
				},
				Execution:    execution,
				PushDeadline: time.Now().Add(time.Minute),
			}
			check, err := Check(ctx, exec, opts.CheckOptions)
			if err != nil || !check.Ready {
				t.Fatalf("fixture readiness: %+v, %v", check, err)
			}
			// Inject a lost response at the write boundary rather than waiting
			// for a real timer. All Git refs and the durable receipt are real.
			send := func(writeCtx context.Context, g gitRepo, request RunOptions, report *RunReport, endpoint, source, target string) error {
				intent, exists, err := readReceipt(common, execution.ExecutionID)
				if err != nil || !exists || intent.Phase != evidencePhaseIntent || intent.SourcePushed {
					t.Fatalf("durable intent before sending: %+v, %v", intent, err)
				}
				if intent.TargetBeforeSHA != before || intent.TaskSHA != execution.ExpectSource || intent.PushRemote != endpoint {
					t.Fatalf("intent did not bind the candidate, lease and endpoint: %+v", intent)
				}
				if deadline, ok := writeCtx.Deadline(); !ok || !deadline.Equal(opts.PushDeadline) {
					t.Fatalf("write context did not carry the original deadline: %v", deadline)
				}
				if tc.landed {
					if err := pushCheckedRun(writeCtx, g, request, report, endpoint, source, target); err != nil {
						t.Fatalf("fixture conditional push: %v", err)
					}
				}
				return context.DeadlineExceeded
			}
			report, err := runCheckedWithPush(ctx, exec, opts, check, send)
			actual := gitOutput(t, fx.Origin, "rev-parse", "refs/heads/develop")
			recorded, exists, readErr := readReceipt(common, execution.ExecutionID)
			if readErr != nil || !exists {
				t.Fatalf("read deadline receipt: %+v, %v", recorded, readErr)
			}
			if tc.landed {
				if err != nil || !report.Integrated || actual != execution.ExpectSource || !recorded.SourcePushed {
					t.Fatalf("landed push was not confirmed: remote=%s report=%+v receipt=%+v error=%v", actual, report, recorded, err)
				}
			} else if !errors.Is(err, context.DeadlineExceeded) || report.Integrated || actual != before || recorded.SourcePushed || recorded.Phase != evidencePhaseIntent {
				t.Fatalf("unconfirmed push lost intent or claimed success: remote=%s report=%+v receipt=%+v error=%v", actual, report, recorded, err)
			}
		})
	}
}
