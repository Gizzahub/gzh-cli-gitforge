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
	Reclaim           ReclaimResult
	Printed           []string
	Integrated        bool
	// Receipt is the durable evidence recorded for an execution-context run;
	// nil for a legacy run.
	Receipt *Receipt
	// IntegrationDuration spans revalidation, the target push and the local
	// target fast-forward of a ready check. Reclaim is outside it.
	IntegrationDuration time.Duration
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
	check, err := Check(ctx, exec, opts.CheckOptions)
	if canceledByCaller(ctx) {
		// An interrupted check is neither ready nor rejected.
		return &RunReport{Check: check}, interruptedBeforePush(ctx, err)
	}
	if err != nil {
		return &RunReport{Check: check}, err
	}
	report, err := runChecked(ctx, exec, opts, check)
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
	// it the receipt, the push, the local fast-forward and reclaim finish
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
	ffErr := ffTargetWorktrees(ctx, exec, g, targetName, sourceSHA)
	stopIntegration()
	if err := ffErr; err != nil {
		report.Reclaim.Failed = append(report.Reclaim.Failed, "fast-forward local target worktree: "+err.Error())
		report.Printed = append(report.Printed, "RECLAIM incomplete: "+strings.Join(report.Reclaim.Failed, "; "))
		return report, err
	}
	return finishRunReclaim(ctx, exec, g, root, common, targetName, report, opts.NoFetch)
}

func finishRemoteWrite(ctx context.Context, g gitRepo, deadline time.Time, pushRemote, sourceSHA, targetName string, send func(context.Context) error) error {
	if deadline.IsZero() {
		return send(ctx)
	}
	writeCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	if err := writeCtx.Err(); err != nil {
		return fmt.Errorf("before the target push: %w", err)
	}
	err := send(writeCtx)
	timedOut := errors.Is(err, context.DeadlineExceeded) || errors.Is(writeCtx.Err(), context.DeadlineExceeded)
	if err == nil || !timedOut {
		return err
	}

	return confirmTimedOutPush(ctx, g, pushRemote, sourceSHA, targetName, err)
}

// Git may have sent the update before its deadline. Keep the durable intent
// and only report success when the actual endpoint proves it.
func confirmTimedOutPush(ctx context.Context, g gitRepo, endpoint, sourceSHA, targetName string, pushErr error) error {
	observeCtx, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	observed, observeErr := exactRemoteSHA(observeCtx, g, endpoint, "refs/heads/"+targetName)
	if observeErr == nil && observed == sourceSHA {
		return nil
	}
	if observeErr != nil {
		return fmt.Errorf("target push outcome unconfirmed after deadline: %w", errors.Join(pushErr, observeErr))
	}
	return fmt.Errorf("target push outcome unconfirmed after deadline (remote observed %s): %w", observed, pushErr)
}

func revalidateRunPair(ctx context.Context, g gitRepo, opts RunOptions, check *CheckReport) (sourceSHA, targetSHA, targetName string, err error) {
	// For a tip-only integration a moved source is an approval mismatch.
	// Pinned releases check that the candidate is still in the source history.
	if !opts.ReleaseCandidate {
		if err := requireExpectedSource(ctx, g, check.Plan.Branch, opts.ExpectSource); err != nil {
			return "", "", "", err
		}
	}
	return revalidateCheckedRefsForExpectedTarget(ctx, g, check, opts.NoFetch, opts.ExpectTarget)
}

func verifyRunFastForward(ctx context.Context, g gitRepo, opts RunOptions, plan TargetPlan, targetSHA, sourceSHA string) error {
	var ancestor bool
	var err error
	if opts.ReleaseCandidate {
		ancestor, err = releaseCandidateAncestor(ctx, g, targetSHA, sourceSHA)
	} else {
		ancestor, err = g.isAncestor(ctx, targetSHA, sourceSHA)
	}
	if err != nil {
		return err
	}
	if !ancestor {
		return fmt.Errorf("%s is not an ancestor of %s; rebase and re-check", plan.Target, plan.Branch)
	}
	return nil
}

func pushCheckedRun(ctx context.Context, g gitRepo, opts RunOptions, report *RunReport, pushRemote, sourceSHA, targetName string) error {
	plan := report.Check.Plan
	if opts.ReleaseCandidate {
		var err error
		pushRemote, err = verifyReleaseCandidateAtPushEndpoint(ctx, g, plan)
		if err != nil {
			return err
		}
	}
	if err := pushFastForwardWithExpectedTarget(ctx, g, pushRemote, plan.Remote, opts.ExpectTarget != "", sourceSHA, targetName, plan.TargetSHA); err != nil {
		return err
	}
	if !opts.ReleaseCandidate {
		return nil
	}
	// A successful push followed by a failed observation is a partial result.
	// Leave the local target checkout alone until the endpoint confirms it.
	report.Integrated = true
	report.SHA = sourceSHA
	observed, err := exactRemoteSHA(ctx, g, pushRemote, "refs/heads/"+targetName)
	report.ReleaseTargetHead = observed
	if err != nil {
		return fmt.Errorf("target push succeeded but the release target could not be verified at the push endpoint: %w", err)
	}
	if observed != sourceSHA {
		return fmt.Errorf("target push succeeded but the release target is now %s instead of %s at the push endpoint", observed, sourceSHA)
	}
	return nil
}

func revalidateCheckedRefs(ctx context.Context, g gitRepo, check *CheckReport, noFetch bool) (sourceSHA, targetSHA, targetName string, err error) {
	return revalidateCheckedRefsForExpectedTarget(ctx, g, check, noFetch, "")
}

func revalidateCheckedRefsForExpectedTarget(ctx context.Context, g gitRepo, check *CheckReport, noFetch bool, expectTarget string) (sourceSHA, targetSHA, targetName string, err error) {
	if check.Plan.Remote != "" && !noFetch {
		if err := g.fetchPrune(ctx, check.Plan.Remote); err != nil {
			return "", "", "", err
		}
	}
	sourceSHA, ok, err := g.revParse(ctx, check.Plan.Branch)
	if err != nil {
		return "", "", "", err
	}
	if check.Plan.ReleaseCandidate {
		if !ok {
			return "", "", "", fmt.Errorf("%w: integration source disappeared", ErrSourceMismatch)
		}
		tracking, exists, trackingErr := g.revParse(ctx, "refs/remotes/"+check.Plan.Branch)
		if trackingErr != nil {
			return "", "", "", trackingErr
		}
		if !exists || tracking != sourceSHA {
			return "", "", "", fmt.Errorf("%w: integration tracking ref is shadowed", ErrSourceMismatch)
		}
		ancestor, ancestryErr := releaseCandidateAncestor(ctx, g, check.Plan.BranchSHA, sourceSHA)
		if ancestryErr != nil {
			return "", "", "", fmt.Errorf("verify release candidate ancestry: %w", ancestryErr)
		}
		if !ancestor {
			return "", "", "", fmt.Errorf("%w: release candidate is no longer in the integration branch", ErrSourceMismatch)
		}
		sourceSHA = check.Plan.BranchSHA
	} else if !ok || sourceSHA != check.Plan.BranchSHA {
		return "", "", "", fmt.Errorf("source branch changed during readiness; re-run check")
	}
	targetName = targetBranchName(check.Plan.Target, check.Plan.Remote)
	targetRef := check.Plan.Target
	if check.Plan.Remote != "" {
		targetRef = check.Plan.Remote + "/" + targetName
	}
	targetSHA, ok, err = g.revParse(ctx, targetRef)
	if err != nil {
		return "", "", "", err
	}
	if !ok {
		targetSHA, ok, err = g.revParse(ctx, check.Plan.Target)
		if err != nil {
			return "", "", "", err
		}
		if !ok {
			return "", "", "", fmt.Errorf("target ref not found after fetch: %s", check.Plan.Target)
		}
		targetRef = check.Plan.Target
	}
	if targetSHA != check.Plan.TargetSHA {
		if expectTarget == "" {
			// Name both commits: a caller relaying only this line must still
			// be able to tell a moved target from any other refusal (ISSUE-61).
			return "", "", "", fmt.Errorf("target branch changed during readiness: %s is %s, readiness checked %s; rebase onto %s and re-run check", targetRef, targetSHA, check.Plan.TargetSHA, targetRef)
		}
		return "", "", "", fmt.Errorf("%w: target %s is %s, expected %s", ErrTargetMismatch, targetRef, targetSHA, check.Plan.TargetSHA)
	}
	return sourceSHA, targetSHA, targetName, nil
}

// verifyReleaseCandidateAtPushEndpoint checks the source at the exact remote
// used for the target push. Missing local objects make the ancestry check fail
// closed, including under --no-fetch.
func verifyReleaseCandidateAtPushEndpoint(ctx context.Context, g gitRepo, plan TargetPlan) (string, error) {
	endpoint, err := pushEndpoint(ctx, g, plan.Remote)
	if err != nil {
		return "", err
	}
	remoteTip, err := exactRemoteSHA(ctx, g, endpoint, "refs/heads/"+plan.Integration.Name)
	if err != nil {
		return "", fmt.Errorf("read release source at push endpoint: %w", err)
	}
	ancestor, err := releaseCandidateAncestor(ctx, g, plan.BranchSHA, remoteTip)
	if err != nil {
		return "", fmt.Errorf("verify release candidate against remote source: %w", err)
	}
	if !ancestor {
		return "", fmt.Errorf("%w: release candidate is no longer in the remote integration history", ErrSourceMismatch)
	}
	return endpoint, nil
}

func pushFastForwardWithExpectedTarget(ctx context.Context, g gitRepo, remote, remoteName string, expectTarget bool, sourceSHA, targetName, checkedTargetSHA string) error {
	if remote == "" {
		return fmt.Errorf("no remote; cannot push the fast-forward")
	}
	if expectTarget {
		if err := requireSoleRefPush(ctx, g, remoteName); err != nil {
			return err
		}
	}
	refspec := sourceSHA + ":refs/heads/" + targetName
	lease := "--force-with-lease=refs/heads/" + targetName + ":" + checkedTargetSHA
	args, destination, err := pushCommand(ctx, g, remote, remoteName)
	if err != nil {
		return err
	}
	if expectTarget {
		// An approved source/target pair may update only the leased branch.
		// --porcelain keeps the rejection verdict machine-readable on stdout,
		// and --no-follow-tags suppresses push.followTags so a stale-lease
		// result cannot conceal an accepted tag update behind a retryable
		// target mismatch.
		args = append(args, "--porcelain", "--no-follow-tags")
	}
	args = append(args, lease, destination, refspec)
	push, err := g.run(ctx, args...)
	if err != nil {
		return err
	}
	if push.ExitCode != 0 {
		detail := pushFailureDetail(push, expectTarget)
		targetRef := targetName
		if remoteName != "" {
			targetRef = remoteName + "/" + targetName
		}
		// The retryable classification is granted only by a complete,
		// unambiguous porcelain record binding the exact leased source and
		// ref, then re-reading the leased destination itself. Stderr prose,
		// mixed or partial output, and any other rejection stay generic.
		if expectTarget {
			if isSolePorcelainStaleLeaseRejection(push, sourceSHA, "refs/heads/"+targetName) {
				actual, moved, refreshErr := targetMovedAtPushEndpoint(ctx, g, remote, remoteName, targetName, checkedTargetSHA, sourceSHA)
				if refreshErr == nil && moved {
					return fmt.Errorf("%w: target %s is %s, expected %s; rebase onto %s and re-run check", ErrTargetMismatch, targetRef, actual, checkedTargetSHA, targetRef)
				}
			}
			return fmt.Errorf("git push %s %s failed: %s", remote, refspec, detail)
		}
		// Without an approved pair the refusal carries no exit-code contract,
		// but it still names the target, both commits and the action, in the
		// words revalidation uses, so a caller can tell a lost race from any
		// other push failure. A target equal to the source may already carry
		// this push and stays generic.
		if strings.Contains(push.Stderr, "(stale info)") {
			actual, moved, refreshErr := targetMovedAtPushEndpoint(ctx, g, remote, remoteName, targetName, checkedTargetSHA, sourceSHA)
			switch {
			case refreshErr == nil && moved:
				return fmt.Errorf("target branch changed before the push: %s is %s, readiness checked %s; rebase onto %s and re-run check (git push: %s)", targetRef, actual, checkedTargetSHA, targetRef, detail)
			case refreshErr != nil:
				return fmt.Errorf("target branch changed before the push: %s current commit unknown (%w), readiness checked %s; rebase onto %s and re-run check (git push: %s)", targetRef, refreshErr, checkedTargetSHA, targetRef, detail)
			}
		}
		return fmt.Errorf("git push %s %s failed: %s", remote, refspec, detail)
	}
	return nil
}

// pushFailureDetail renders a generic push failure. Porcelain mode moves the
// per-ref record from stderr to stdout, so the opt-in path appends stdout or
// the reason would be invisible to the operator.
func pushFailureDetail(push *gitcmd.Result, expectTarget bool) string {
	detail := strings.TrimSpace(push.Stderr)
	if !expectTarget {
		return detail
	}
	if porcelain := strings.TrimSpace(push.Stdout); porcelain != "" && porcelain != detail {
		detail = strings.TrimSpace(detail + "\n" + porcelain)
	}
	return detail
}

// requireSoleRefPush rejects mirror remotes before an immutable request runs.
// --mirror can expand a refspec into a repository-wide update, which violates
// the approved pair even when the target lease itself later rejects.
func requireSoleRefPush(ctx context.Context, g gitRepo, remote string) error {
	if remote == "" {
		return fmt.Errorf("no remote name for immutable target push")
	}
	res, err := g.run(ctx, "config", "--bool", "--get", "remote."+remote+".mirror")
	if err != nil {
		return err
	}
	if res.ExitCode == 0 && strings.EqualFold(strings.TrimSpace(res.Stdout), "true") {
		return fmt.Errorf("remote %s is mirror-configured; immutable target push requires one explicit ref", remote)
	}
	return nil
}

// targetMovedAtPushEndpoint proves movement at the exact destination passed to
// git push. Tracking refs may have a different fetch URL, and a remote can
// have multiple push URLs, so either ambiguity deliberately keeps the generic
// push error instead of claiming the request is safely retryable.
func targetMovedAtPushEndpoint(ctx context.Context, g gitRepo, pushRemote, remoteName, targetName, expected, source string) (actual string, moved bool, err error) {
	endpoint, err := pushEndpoint(ctx, g, remoteName)
	if err != nil {
		return "", false, err
	}
	if pushRemote != remoteName {
		actualPush, err := canonicalPushEndpoint(pushRemote)
		if err != nil || actualPush != endpoint {
			return "", false, fmt.Errorf("push destination differs from verified remote endpoint")
		}
	}
	actual, err = exactRemoteSHA(ctx, g, endpoint, "refs/heads/"+targetName)
	if err != nil {
		return "", false, err
	}
	// A target equal to the source proves this push (or a concurrent equivalent
	// push) may already have landed. Preserve the generic failure and intent
	// receipt for cleanup/reconciliation; it is not safe to request a rerun.
	return actual, actual != expected && actual != source, nil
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
