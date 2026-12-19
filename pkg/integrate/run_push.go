// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package integrate

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/gizzahub/gzh-cli-gitforge/internal/gitcmd"
)

// finishRemoteWrite sends the conditional target write under the run's push
// deadline. A write that times out is reported as it ended, or as confirmed
// by the endpoint, never as a guess.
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
