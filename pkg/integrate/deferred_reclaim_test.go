// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package integrate

import (
	"context"
	"errors"
	"testing"
)

func TestDeferredRemoteReclaimRequiresSeparateCleanupAdmission(t *testing.T) {
	f := newCleanupRetryFX(t, "@true")
	ctx := context.Background()
	worktree := resolvePath(t, f.fx.Worktree)
	branchRef := "refs/heads/" + f.taskBranch
	report, err := Run(ctx, f.exec, RunOptions{
		CheckOptions: CheckOptions{
			RepoPath: f.fx.Worktree, Target: f.target, ExpectTarget: f.remoteTargetTip(t),
		},
		Execution:          &f.execution,
		DeferRemoteReclaim: true,
	})
	if !errors.Is(err, ErrRemoteReclaimDeferred) || RunExitCode(report, err) != RunExitReclaimIncomplete {
		t.Fatalf("deferred run: report=%+v err=%v", report, err)
	}
	proof := BuildRunProtocol(report, err, RunExitReclaimIncomplete)
	if !proof.SourcePushed || !proof.WorktreeRemoved || !proof.LocalBranchRemoved || !proof.RemoteBranchRetained || proof.RemoteBranchRemoved {
		t.Fatalf("unexpected integration proof: %+v", proof)
	}
	if receipt := f.receipt(t); !receipt.DeferRemoteReclaim || receipt.Phase != evidencePhasePushed {
		t.Fatalf("remote retention intent was not durable: %+v", receipt)
	}
	if got := f.remoteTargetTip(t); got != f.taskSHA {
		t.Fatalf("target = %s, want %s", got, f.taskSHA)
	}

	f.amendReceiptRaw(t, func(r *Receipt) { r.Claim = deadHolderClaim(t) })
	if _, err := f.cleanup(t, f.execution.Generation); !errors.Is(err, ErrRemoteReclaimDeferred) {
		t.Fatalf("ordinary cleanup must preserve the deferred branch: %v", err)
	}
	if got := gitOutput(t, f.fx.Origin, "rev-parse", branchRef); got != f.taskSHA {
		t.Fatalf("retained remote branch = %s, want %s", got, f.taskSHA)
	}

	opts := CleanupOptions{
		RepoPath: f.fx.Clone, ExecutionID: f.execution.ExecutionID,
		Generation: f.execution.Generation, ReclaimDeferredRemote: true,
	}
	cleanup, err := CleanupRetry(ctx, f.exec, opts)
	if err != nil || cleanup == nil || !cleanup.Complete {
		t.Fatalf("admitted cleanup: report=%+v err=%v", cleanup, err)
	}
	f.assertResidualsGone(t, worktree)
	if got := f.remoteTargetTip(t); got != f.taskSHA {
		t.Fatalf("cleanup moved target = %s, want %s", got, f.taskSHA)
	}
}

func TestDeferredRemoteReclaimIntentCannotChangeOnResume(t *testing.T) {
	f := newCleanupRetryFX(t, "@true")
	before := f.remoteTargetTip(t)
	f.seedReceipt(t, evidencePhaseIntent, resolvePath(t, f.fx.Worktree))
	f.amendReceiptRaw(t, func(r *Receipt) { r.DeferRemoteReclaim = true })
	_, err := Run(context.Background(), f.exec, RunOptions{
		CheckOptions: CheckOptions{RepoPath: f.fx.Worktree, Target: f.target, ExpectTarget: before},
		Execution:    &f.execution,
	})
	if !errors.Is(err, ErrEvidenceReplay) {
		t.Fatalf("resume without recorded retention policy = %v", err)
	}
	if got := f.remoteTargetTip(t); got != before {
		t.Fatalf("refused replay moved target = %s, want %s", got, before)
	}
	f.assertResidualsIntact(t, resolvePath(t, f.fx.Worktree))
}

func TestDeferredRunLeavesUnexpectedRemoteAbsenceForCleanup(t *testing.T) {
	f := newCleanupRetryFX(t, "@true")
	f.seedReceipt(t, evidencePhasePushed, resolvePath(t, f.fx.Worktree))
	f.amendReceiptRaw(t, func(r *Receipt) { r.DeferRemoteReclaim = true })

	receipt := f.receipt(t)
	err := recordEvidenceReclaim(context.Background(), f.common, receipt, ReclaimResult{
		Failed:              []string{"exact remote retention is unproven"},
		RemovedWorktree:     true,
		RemovedLocalBranch:  true,
		RemovedRemoteBranch: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if stored := f.receipt(t); stored.Phase != evidencePhasePushed || !stored.RemoteBranchRemoved {
		t.Fatalf("expected remote absence to be recorded with cleanup still pending: %+v", stored)
	}
}
