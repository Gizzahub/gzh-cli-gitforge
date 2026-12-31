// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package integrate

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/gizzahub/gzh-cli-gitforge/internal/gitcmd"
	"github.com/gizzahub/gzh-cli-gitforge/pkg/config"
)

// RunOptions configures a fast-forward integrate and reclaim.
type RunOptions struct {
	CheckOptions
	// Execution is the optional durable-evidence context (TASK-302). Absent
	// keeps the legacy run behavior; present, it must be complete and valid,
	// and the run records a receipt before it pushes.
	Execution *ExecutionContext
	// PushDeadline bounds a pinned integration up to its remote write.
	// Recovery and local reclaim may continue after this deadline.
	PushDeadline time.Time
	// DeferRemoteReclaim keeps the published task ref for consumers of this SHA.
	DeferRemoteReclaim bool
	// ReportTargetWorktrees leaves every worktree that has the target branch
	// checked out untouched and lists it in RunReport.TargetWorktrees. Without
	// it a ready run fast-forwards the first such worktree after the push,
	// from the background of a caller such as a task runtime.
	ReportTargetWorktrees bool
}

// RunReport is the result of integrate run.
type RunReport struct {
	Check  *CheckReport
	Source string
	Target string
	SHA    string
	// ReleaseTargetHead is the target observed at the actual push endpoint
	// after a pinned release push. Empty means that observation was unavailable.
	ReleaseTargetHead string
	// TargetWorktrees lists the worktrees that have the target branch checked
	// out, as observed after the push. Only a run with ReportTargetWorktrees
	// sets it, and nil means none is checked out. TargetWorktreesError says
	// why they could not be listed.
	TargetWorktrees      []TargetWorktree
	TargetWorktreesError string
	Reclaim              ReclaimResult
	Printed              []string
	Integrated           bool
	// Receipt is the durable evidence recorded for an execution-context run;
	// nil for a legacy run.
	Receipt *Receipt
	// IntegrationDuration spans revalidation, the target push and the local
	// target step (fast-forward or report) of a ready check. Reclaim is
	// outside it. CheckDuration and ReclaimDuration are those two calls
	// alone. The measured flags stay false when the call did not run, so a
	// finished call of zero is distinct from a call that was skipped.
	IntegrationDuration     time.Duration
	CheckDuration           time.Duration
	checkDurationMeasured   bool
	ReclaimDuration         time.Duration
	reclaimDurationMeasured bool
	// pastIntent marks that the run crossed its intent boundary, after which
	// cancellation no longer applies.
	pastIntent bool
}

// ErrInterrupted reports that the caller's context was canceled, by a signal
// or otherwise, before the run reached its intent boundary. Nothing was
// pushed, and an interrupted check is no verdict. An expired deadline is not
// an interrupt: it is reported as the deadline error.
var ErrInterrupted = errors.New("interrupted before the target push")

func canceledByCaller(ctx context.Context) bool {
	return errors.Is(ctx.Err(), context.Canceled)
}

func interruptedBeforePush(ctx context.Context, err error) error {
	if err == nil {
		return fmt.Errorf("%w: %w", ErrInterrupted, context.Cause(ctx))
	}
	return fmt.Errorf("%w: %w: %w", ErrInterrupted, context.Cause(ctx), err)
}

// Run fast-forwards the target and reclaims the task branch.
// Reclaim only matches declared taskPattern. No pattern → reclaim nothing.
func Run(ctx context.Context, exec *gitcmd.Executor, opts RunOptions) (*RunReport, error) {
	if opts.DeferRemoteReclaim && (opts.Execution == nil || opts.ExpectTarget == "" || opts.NoFetch || opts.Release || opts.ReleaseCandidate || opts.Hotfix || opts.DirectToDefault) {
		return nil, fmt.Errorf("deferred remote reclaim requires a pinned integration target, live remote verification, and a durable execution record")
	}
	if !opts.PushDeadline.IsZero() {
		if opts.Execution == nil || opts.ExpectTarget == "" || opts.Release || opts.ReleaseCandidate || opts.Hotfix || opts.DirectToDefault {
			return nil, fmt.Errorf("push deadline requires a pinned integration with a durable execution record")
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, opts.PushDeadline)
		defer cancel()
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("before the target push: %w", err)
		}
	}
	report, err := run(ctx, exec, opts)
	// A cancellation that stopped any step before the intent boundary is an
	// interrupt; past the boundary the context no longer applies.
	if err != nil && canceledByCaller(ctx) && (report == nil || !report.pastIntent) && !errors.Is(err, ErrInterrupted) {
		err = interruptedBeforePush(ctx, err)
	}
	return report, err
}

func run(ctx context.Context, exec *gitcmd.Executor, opts RunOptions) (*RunReport, error) {
	if exec == nil {
		return nil, fmt.Errorf("git executor is nil")
	}
	// A malformed or partial execution context is rejected before any check
	// or mutation: evidence identity is all-or-nothing.
	if err := opts.Execution.Validate(); err != nil {
		return nil, err
	}
	if opts.Execution != nil {
		opts.ExpectSource = opts.Execution.ExpectSource
	}
	if opts.ReleaseCandidate && opts.Execution != nil {
		return nil, fmt.Errorf("--release-candidate cannot be combined with an execution record")
	}
	if err := requireHotfixRun(opts); err != nil {
		return nil, err
	}
	if err := rejectUnconfirmedHeuristicTarget(ctx, exec, opts.CheckOptions); err != nil {
		return nil, err
	}
	taskFence, err := acquireTaskResourceFence(ctx, exec, opts.RepoPath, opts.Branch)
	if err != nil {
		return nil, err
	}
	defer taskFence.release()
	if opts.Execution != nil {
		dir := strings.TrimSpace(opts.RepoPath)
		if dir == "" {
			dir = "."
		}
		g := newGitRepo(exec, dir)
		if !g.isRepo(ctx) {
			return nil, fmt.Errorf("not a git repository: %s", dir)
		}
		common, err := g.output(ctx, "rev-parse", "--path-format=absolute", "--git-common-dir")
		if err != nil || common == "" {
			if err == nil {
				err = fmt.Errorf("git common directory is empty")
			}
			return nil, fmt.Errorf("resolve execution run common directory: %w", err)
		}
		runLock, err := acquireExecutionRunLock(common, opts.Execution.ExecutionID)
		if err != nil {
			return nil, err
		}
		defer runLock.release()
	}
	// Nothing holds the target: a concurrent integration of it is detected
	// by revalidation and the exact lease push, and refused, never awaited.
	opts.requireConfirmedTarget = true
	opts.pinnedRun = !opts.Release && !opts.Hotfix && opts.ExpectSource != "" && opts.ExpectTarget != ""
	checkStarted := time.Now()
	check, err := Check(ctx, exec, opts.CheckOptions)
	checkElapsed := time.Since(checkStarted)
	if canceledByCaller(ctx) {
		// An interrupted check is neither ready nor rejected.
		report := &RunReport{Check: check}
		report.recordCheckDuration(checkElapsed)
		return report, interruptedBeforePush(ctx, err)
	}
	if err != nil {
		report := &RunReport{Check: check}
		report.recordCheckDuration(checkElapsed)
		return report, err
	}
	report, err := runChecked(ctx, exec, opts, check)
	if report == nil {
		report = &RunReport{Check: check}
	}
	report.recordCheckDuration(checkElapsed)
	return report, err
}

// rejectUnconfirmedHeuristicTarget keeps a remote HEAD fallback observable in
// Check but requires Run callers to confirm it before any merge or push.
// Explicit targets and controller policies are already confirmation.
func rejectUnconfirmedHeuristicTarget(ctx context.Context, exec *gitcmd.Executor, opts CheckOptions) error {
	if strings.TrimSpace(opts.Target) != "" || strings.TrimSpace(opts.ControllerConfig) != "" {
		return nil
	}
	if err := normalizeExpectedApprovals(&opts); err != nil {
		return err
	}
	g, root, err := openCheckRepo(ctx, exec, opts.RepoPath)
	if err != nil {
		return err
	}
	// A release needs an explicit target (it returned above); Check reports
	// the same refusal without reading any declaration before the fetch.
	if opts.Release {
		return ErrReleaseNeedsTarget
	}
	decl, err := config.LoadRepoRootTaskPattern(root)
	if err != nil {
		return err
	}
	if len(opts.IntegrationConfig) == 0 {
		opts.IntegrationConfig = decl.IntegrationBranch
	}
	integration, err := ResolveIntegrationBranch(ctx, exec, g.dir, opts.IntegrationConfig)
	if err != nil {
		return err
	}
	if integration.Source != SourceHeuristic {
		return nil
	}
	// Check resolves expectation mismatches before its git checks. Preserve
	// that ordering while still stopping a heuristic run before a merge or
	// push.
	if opts.ExpectSource != "" || opts.ExpectTarget != "" {
		if _, err := resolveTarget(ctx, g, exec, opts); err != nil {
			return err
		}
	}
	return unconfirmedIntegrationTargetError(integration.Name)
}

// rejectHeuristicRunPlan rechecks the authoritative plan after the fetch.
// The early precheck alone cannot authorize a declaration that changes later.
func rejectHeuristicRunPlan(plan TargetPlan, opts CheckOptions) error {
	if opts.requireConfirmedTarget && strings.TrimSpace(opts.Target) == "" && strings.TrimSpace(opts.ControllerConfig) == "" && plan.Integration.Source == SourceHeuristic {
		return unconfirmedIntegrationTargetError(plan.Integration.Name)
	}
	return nil
}

func unconfirmedIntegrationTargetError(name string) error {
	return fmt.Errorf("integration target %s is inferred from the remote HEAD; declare branch.integrationBranch in the repository .gz-git.yaml, pass --controller-config, or confirm with --target %s --direct-to-default", name, name)
}

// runChecked continues an integration from an immutable readiness report.
// It deliberately revalidates the checked source and target before
// any push or reclaim action.
func runChecked(ctx context.Context, exec *gitcmd.Executor, opts RunOptions, check *CheckReport) (*RunReport, error) {
	return runCheckedWithPush(ctx, exec, opts, check, pushCheckedRun)
}

// checkedPush sends the conditional write after the run has stored its intent.
type checkedPush func(context.Context, gitRepo, RunOptions, *RunReport, string, string, string) error

func runCheckedWithPush(ctx context.Context, exec *gitcmd.Executor, opts RunOptions, check *CheckReport, push checkedPush) (*RunReport, error) {
	if exec == nil {
		return nil, fmt.Errorf("git executor is nil")
	}
	if check == nil {
		return nil, fmt.Errorf("readiness report is nil")
	}
	report := &RunReport{Check: check, Source: check.Plan.Branch, Target: check.Plan.Target}
	if !check.Ready {
		return report, fmt.Errorf("not ready")
	}
	started := time.Now()
	stopIntegration := sync.OnceFunc(func() { report.IntegrationDuration = time.Since(started) })
	defer stopIntegration()

	dir := strings.TrimSpace(opts.RepoPath)
	if dir == "" {
		dir = "."
	}
	g := newGitRepo(exec, dir)
	g.isolatedJudgment = opts.ReleaseCandidate
	root, err := g.toplevel(ctx)
	if err != nil {
		return report, err
	}
	g.dir = root
	if err := revalidateController(ctx, g, check); err != nil {
		return report, err
	}

	sourceSHA, targetSHA, targetName, err := revalidateRunPair(ctx, g, opts, check)
	if err != nil {
		return report, err
	}
	if err := verifyRunFastForward(ctx, g, opts, check.Plan, targetSHA, sourceSHA); err != nil {
		return report, err
	}
	if err := revalidateController(ctx, g, check); err != nil {
		return report, err
	}

	pushRemote := check.Plan.Remote
	if check.Controller != nil {
		pushRemote = check.Controller.RemoteURL
	}
	common, err := g.output(ctx, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil || common == "" {
		if err == nil {
			err = fmt.Errorf("git common directory is empty")
		}
		return report, err
	}
	// The intent boundary. Before it a canceled context stops the run; past
	// it the receipt, the push, the local target step and reclaim finish
	// regardless, because a caller relies on gz-git completing them once intent is
	// durable. The CLI handles only the first signal, so a second one still
	// terminates the process.
	if canceledByCaller(ctx) {
		return report, interruptedBeforePush(ctx, nil)
	}
	if ctx.Err() != nil {
		return report, fmt.Errorf("before the target push: %w", context.Cause(ctx))
	}
	ctx = context.WithoutCancel(ctx)
	report.pastIntent = true
	// Intent is durable before the push: a crash past this point leaves
	// evidence cleanup can reconcile against the remote, never folklore.
	if opts.Execution != nil {
		intentCtx := ctx
		if !opts.PushDeadline.IsZero() {
			var cancelIntent context.CancelFunc
			intentCtx, cancelIntent = context.WithDeadline(ctx, opts.PushDeadline)
			defer cancelIntent()
		}
		receipt, err := beginRunEvidence(intentCtx, exec, g, common, opts, check, sourceSHA, targetName)
		if err != nil {
			return report, err
		}
		report.Receipt = receipt
		pushRemote = receipt.PushRemote
	}
	send := func(writeCtx context.Context) error {
		return push(writeCtx, g, opts, report, pushRemote, sourceSHA, targetName)
	}
	if err := finishRemoteWrite(ctx, g, opts.PushDeadline, pushRemote, sourceSHA, targetName, send); err != nil {
		return report, err
	}
	if report.Receipt != nil {
		if err := markEvidencePushed(ctx, common, report.Receipt); err != nil {
			return report, err
		}
	}
	report.Integrated = true
	report.SHA = sourceSHA
	report.Printed = append(report.Printed, fmt.Sprintf("INTEGRATED %s (%s) -> %s/%s", check.Plan.Branch, sourceSHA, check.Plan.Remote, targetName))
	// A checked-out target worktree is the owner's working tree. A caller
	// that runs in the background asks to have it reported and tells its
	// owner to fast-forward it in the foreground, where a refusal is seen in
	// full. The default keeps updating the first such worktree here.
	if opts.ReportTargetWorktrees {
		reportTargetWorktrees(ctx, g, report, targetName, sourceSHA)
	} else if ffErr := ffTargetWorktrees(ctx, exec, g, targetName, sourceSHA); ffErr != nil {
		report.Reclaim.Failed = append(report.Reclaim.Failed, "fast-forward local target worktree: "+ffErr.Error())
		report.Printed = append(report.Printed, "RECLAIM incomplete: "+strings.Join(report.Reclaim.Failed, "; "))
		stopIntegration()
		return report, ffErr
	}
	stopIntegration()
	reclaimStarted := time.Now()
	report, err = finishRunReclaim(ctx, exec, g, root, common, targetName, report, opts.NoFetch)
	if report != nil {
		report.recordReclaimDuration(time.Since(reclaimStarted))
	}
	return report, err
}

func ffTargetWorktrees(ctx context.Context, exec *gitcmd.Executor, g gitRepo, targetName, sourceSHA string) error {
	trees, err := g.listWorktrees(ctx)
	if err != nil {
		return fmt.Errorf("integrated but listing worktrees failed: %w", err)
	}
	for _, wt := range trees {
		if wt.Branch != targetName {
			continue
		}
		tg := newGitRepo(exec, wt.Path)
		res, err := tg.run(ctx, "merge", "--ff-only", sourceSHA)
		if err != nil || (res != nil && res.ExitCode != 0) {
			detail := ""
			if res != nil {
				detail = strings.TrimSpace(res.Stderr)
			}
			if err != nil && detail == "" {
				detail = err.Error()
			}
			return fmt.Errorf("remote integrated but local target worktree failed: %s: %s", wt.Path, detail)
		}
		break
	}
	return nil
}

func finishRunReclaim(ctx context.Context, exec *gitcmd.Executor, g gitRepo, root, common, targetName string, report *RunReport, noFetch bool) (*RunReport, error) {
	if err := revalidateController(ctx, g, report.Check); err != nil {
		return report, err
	}
	decl, loadErr := checkedPlanDeclaration(ctx, g, root, report.Check, report.SHA)
	if report.Check.Controller != nil {
		decl.Patterns = append([]string(nil), report.Check.Controller.TaskPattern...)
		decl.Facts = nil
		loadErr = nil
	}
	if loadErr != nil {
		report.Reclaim.Skipped = "reclaim nothing: " + loadErr.Error()
		report.Printed = append(report.Printed, "RECLAIM skipped: "+report.Reclaim.Skipped)
	} else {
		pushRemote := controllerPushRemote(report.Check)
		if report.Receipt != nil {
			pushRemote = report.Receipt.pushRemote()
		}
		report.Reclaim = reclaimAfter(ctx, exec, g, reclaimOpts{
			Branch:       report.Check.Plan.Branch,
			TargetBranch: targetName,
			DefaultName:  defaultBranchName(report.Check.Plan.DefaultRef, report.Check.Plan.Remote),
			Integration:  report.Check.Plan.Integration.Name,
			Remote:       report.Check.Plan.Remote,
			PushRemote:   pushRemote,
			TaskSHA:      report.SHA,
			Patterns:     decl.Patterns,
			Facts:        decl.Facts,
			NoFetch:      noFetch,
			Receipt:      report.Receipt,
		})
		if report.Reclaim.Skipped != "" {
			report.Printed = append(report.Printed, "RECLAIM skipped: "+report.Reclaim.Skipped)
		}
		if len(report.Reclaim.Done) > 0 {
			report.Printed = append(report.Printed, "RECLAIMED "+report.Check.Plan.Branch+" — "+strings.Join(report.Reclaim.Done, " "))
		}
		if report.Reclaim.Incomplete() {
			report.Printed = append(report.Printed, "RECLAIM incomplete: "+strings.Join(report.Reclaim.Failed, "; "))
		}
	}
	// The reclaim results are durable even when incomplete: a crashed
	// reclaim is exactly what cleanup retry resumes from.
	if report.Receipt != nil {
		if err := recordEvidenceReclaim(ctx, common, report.Receipt, report.Reclaim); err != nil {
			return report, err
		}
	}
	if report.Reclaim.RemoteBranchRetained && !report.Reclaim.Incomplete() {
		report.Printed = append(report.Printed, "RECLAIM deferred: remote task branch retained at the integrated commit")
		return report, ErrRemoteReclaimDeferred
	}
	return report, nil
}

func controllerPushRemote(check *CheckReport) string {
	if check != nil && check.Controller != nil {
		return check.Controller.RemoteURL
	}
	return ""
}

// FormatRun renders integrate/reclaim lines.
func FormatRun(r *RunReport) string {
	if r == nil {
		return ""
	}
	var b strings.Builder
	if r.Check != nil {
		b.WriteString(FormatCheck(r.Check))
		b.WriteByte('\n')
	}
	for _, line := range r.Printed {
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return b.String()
}

// requireExpectedSource re-reads the source and holds it to --expect-source.
func requireExpectedSource(ctx context.Context, g gitRepo, branch, raw string) error {
	if raw == "" {
		return nil
	}
	expect, err := NormalizeExpectSource(raw)
	if err != nil {
		return err
	}
	_, err = resolveSource(ctx, g, branch, expect)
	return err
}
