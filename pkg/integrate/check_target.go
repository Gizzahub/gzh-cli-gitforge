// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package integrate

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/gizzahub/gzh-cli-gitforge/internal/gitcmd"
	"github.com/gizzahub/gzh-cli-gitforge/pkg/config"
)

// ErrImplicitSourceIsTarget reports a bare integrate invocation from the
// resolved target branch. Callers should retry from a task-branch worktree.
var ErrImplicitSourceIsTarget = errors.New("implicit source branch is the integration target")

// ErrSourceMismatch reports a source that is not the caller's expected
// commit. Nothing has been measured or pushed for it.
var ErrSourceMismatch = errors.New("source is not the expected commit")

// ErrTargetMismatch reports a destination that is not the caller's approved
// target tip. It is safe for callers to retry only after revalidation.
var ErrTargetMismatch = errors.New("target is not the expected commit")

// ErrInvalidExpectSource reports a --source value that is not a full
// object ID.
var ErrInvalidExpectSource = errors.New("--source must be a full 40- or 64-digit hex commit")

// ErrInvalidExpectTarget reports a pinned --target <ref>@<sha> whose pin is
// not a full object ID.
var ErrInvalidExpectTarget = errors.New("--target <ref>@<sha> pin must be a full 40- or 64-digit hex commit")

// NormalizeExpectSource accepts a full SHA-1 or SHA-256 object ID and returns
// it lowercased, the spelling git rev-parse prints. Abbreviations are
// rejected: an approval names one commit, not a prefix that may later match
// two.
func NormalizeExpectSource(raw string) (string, error) {
	return normalizeExpectedSHA(raw, ErrInvalidExpectSource)
}

// NormalizeExpectTarget accepts the same full object-ID syntax as
// NormalizeExpectSource, but keeps target approval errors distinct for callers
// and machine protocols.
func NormalizeExpectTarget(raw string) (string, error) {
	return normalizeExpectedSHA(raw, ErrInvalidExpectTarget)
}

func normalizeExpectedSHA(raw string, invalid error) (string, error) {
	sha := strings.ToLower(strings.TrimSpace(raw))
	if len(sha) != 40 && len(sha) != 64 {
		return "", fmt.Errorf("%w: %q", invalid, raw)
	}
	for _, r := range sha {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return "", fmt.Errorf("%w: %q", invalid, raw)
		}
	}
	return sha, nil
}

// normalizeExpectedApprovals validates the caller's expected source and target
// commits and stores their normalized, git-printed spellings on opts, keeping
// the source and target approval errors distinct.
func normalizeExpectedApprovals(opts *CheckOptions) error {
	if opts.ExpectSource != "" {
		expect, err := NormalizeExpectSource(opts.ExpectSource)
		if err != nil {
			return err
		}
		opts.ExpectSource = expect
	}
	if opts.ExpectTarget != "" {
		expect, err := NormalizeExpectTarget(opts.ExpectTarget)
		if err != nil {
			return err
		}
		opts.ExpectTarget = expect
	}
	return nil
}

// TargetPlan is the resolved check/run destination.
type TargetPlan struct {
	Branch      string
	BranchSHA   string
	Remote      string
	Target      string
	TargetSHA   string
	DefaultRef  string
	Integration Resolution
	HeadSHA     string
	Release     bool
	// ReleaseCandidate distinguishes a pinned candidate from the live source tip.
	ReleaseCandidate bool
	SourceTip        string
	// Hotfix reports a landing on the default branch without a release
	// (hotfix.go).
	Hotfix bool
	// sourceDeclaration is the declaration committed at BranchSHA; a release
	// reads it once after the fetch. Empty for any other plan.
	sourceDeclaration config.TaskPatternDecl
	// targetIntegration is the integrationBranch declared at TargetSHA and
	// targetDeclarationSource the root file declaring it; a release reads
	// them once after the fetch and gates on them. Empty for any other plan.
	targetIntegration       config.BranchList
	targetDeclarationSource string
	// gateIntegration is the integrationBranch committed on the default
	// branch at gateCommit, and gateDeclarationSource the root file declaring
	// it. They gate an integration that follows the repository declaration
	// (gate_declaration.go) and are empty when the working tree's value
	// gates. gateDeclarationProblem says why a declaration found there could
	// not be used.
	gateIntegration        config.BranchList
	gateDeclarationSource  string
	gateCommit             string
	gateDeclarationProblem string
}

// releasesRemoteRef reports a release whose source is the remote-tracking
// integration ref (origin/develop). That ref is the remote's state by
// definition: it has no upstream, it is never checked out, and HEAD says
// nothing about it, so the task-branch working-tree and push rows do not
// apply and its tree is measured in a detached worktree instead.
func (p TargetPlan) releasesRemoteRef() bool {
	return p.Release && p.Remote != "" && p.Integration.Name != "" && p.Branch == p.Remote+"/"+p.Integration.Name
}

func initialSourcePlan(ctx context.Context, g gitRepo, opts CheckOptions) (TargetPlan, error) {
	var plan TargetPlan

	implicitSource := strings.TrimSpace(opts.Branch) == ""
	branch := strings.TrimSpace(opts.Branch)
	var head string
	var err error
	if implicitSource {
		head, branch, err = g.branchPair(ctx, false)
		if err != nil {
			return plan, err
		}
	}
	if branch == "" || branch == "HEAD" {
		return plan, fmt.Errorf("detached HEAD — pass a branch")
	}
	if err := gitcmd.SanitizeBranchName(branch); err != nil {
		return plan, fmt.Errorf("invalid branch: %w", err)
	}
	plan.Branch = branch

	if !implicitSource {
		head, err = g.headSHA(ctx)
		if err != nil {
			return plan, err
		}
	}
	plan.HeadSHA = head
	return plan, nil
}

func resolveTarget(ctx context.Context, g gitRepo, exec *gitcmd.Executor, opts CheckOptions) (TargetPlan, error) {
	plan, err := initialSourcePlan(ctx, g, opts)
	if err != nil {
		return plan, err
	}
	implicitSource := strings.TrimSpace(opts.Branch) == ""
	branch := plan.Branch
	remote, err := detectRemote(ctx, g, branch)
	if err != nil {
		return plan, err
	}
	plan.Remote = remote

	if err := planFetchDefault(ctx, g, remote, &plan, opts); err != nil {
		return plan, err
	}

	if err := resolvePlannedSource(ctx, g, &plan, opts); err != nil {
		return plan, err
	}

	var releaseTargetSHA string
	if opts.Release {
		if releaseTargetSHA, err = readReleaseDeclarations(ctx, g, &plan, &opts); err != nil {
			return plan, err
		}
	}

	target := strings.TrimSpace(opts.Target)
	// An explicit target needs no working-tree default. Resolve that policy
	// only if the committed gate is absent or unusable.
	deferredDefault := target != "" && opts.gateOnDefaultBranchDeclaration
	if !deferredDefault {
		plan.Integration, err = ResolveIntegrationBranch(ctx, exec, g.dir, opts.IntegrationConfig)
		if err != nil {
			return plan, err
		}
	}
	if target == "" {
		var err error
		target, err = resolveDefaultTarget(ctx, g, opts, plan.Integration, remote)
		if err != nil {
			return plan, err
		}
	}
	if err := gitcmd.SanitizeBranchName(target); err != nil {
		return plan, fmt.Errorf("invalid --target: %w", err)
	}
	// The default branch's committed integrationBranch gates the integration,
	// not the branch being judged (gate_declaration.go). The working tree's
	// value above only picked the default target.
	if opts.gateOnDefaultBranchDeclaration {
		if err := applyDefaultBranchDeclaration(ctx, g, exec, &plan); err != nil {
			return plan, asHotfixRefusal(ctx, opts.Hotfix, err)
		}
	}
	if deferredDefault && len(plan.gateIntegration) == 0 {
		plan.Integration, err = ResolveIntegrationBranch(ctx, exec, g.dir, opts.IntegrationConfig)
		if err != nil {
			return plan, err
		}
	}
	if err := validateTarget(plan, target, opts); err != nil {
		return plan, gateError(plan, err)
	}
	if implicitSource && plan.Branch == targetBranchName(target, plan.Remote) {
		return plan, fmt.Errorf("%w: %s; run branch-integrate from a task-branch worktree", ErrImplicitSourceIsTarget, plan.Branch)
	}
	tsha, ok, err := g.revParse(ctx, target)
	if err != nil {
		return plan, err
	}
	if !ok {
		return plan, fmt.Errorf("target ref not found: %s", target)
	}
	if err := checkTargetSHA(target, tsha, releaseTargetSHA, opts.ExpectTarget); err != nil {
		return plan, err
	}
	plan.Target = target
	plan.TargetSHA = tsha
	plan.Release = opts.Release
	plan.ReleaseCandidate = opts.ReleaseCandidate
	plan.Hotfix = opts.Hotfix
	if err := requireLandingRules(ctx, g, plan); err != nil {
		return plan, err
	}
	return plan, rejectHeuristicRunPlan(plan, opts)
}

// resolvePlannedSource runs after the fetch. A tip-only integration compares
// the observed source with its pin. A pinned release checks ancestry and keeps
// both the observed integration tip and the candidate to be promoted.
func resolvePlannedSource(ctx context.Context, g gitRepo, plan *TargetPlan, opts CheckOptions) error {
	if !opts.ReleaseCandidate {
		sha, err := resolveSource(ctx, g, plan.Branch, opts.ExpectSource)
		plan.BranchSHA = sha
		return err
	}
	tip, err := resolveSource(ctx, g, plan.Branch, "")
	if err != nil {
		return err
	}
	candidate, ok, err := g.revParse(ctx, opts.ExpectSource)
	if err != nil || !ok || candidate != opts.ExpectSource {
		return fmt.Errorf("%w: release candidate is unavailable or not a commit", ErrSourceMismatch)
	}
	ancestor, err := releaseCandidateAncestor(ctx, g, candidate, tip)
	if err != nil {
		return fmt.Errorf("verify release candidate ancestry: %w", err)
	}
	if !ancestor {
		return fmt.Errorf("%w: release candidate is not in the integration branch history", ErrSourceMismatch)
	}
	plan.SourceTip, plan.BranchSHA = tip, candidate
	return nil
}

// resolveSource reads the source commit and holds it to the caller's
// expectation, if any.
func resolveSource(ctx context.Context, g gitRepo, branch, expect string) (string, error) {
	sha, ok, err := g.revParse(ctx, branch)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("branch not found: %s", branch)
	}
	if expect != "" && sha != expect {
		return "", fmt.Errorf("%w: source %s is %s, expected %s", ErrSourceMismatch, branch, sha, expect)
	}
	return sha, nil
}

// readReleaseDeclarations reads a release's declarations after the fetch and
// returns the target commit it read. The declaration committed at the source
// is strictly validated, but the integration branch the release may promote
// is the one the target commit declares: a source cannot authorize its own
// promotion. The source's integrationBranch is never a fallback; with none
// declared at the target the heuristic applies and refuses the release.
func readReleaseDeclarations(ctx context.Context, g gitRepo, plan *TargetPlan, opts *CheckOptions) (string, error) {
	decl, err := loadPlanDeclaration(ctx, g, g.dir, true, plan.BranchSHA)
	if err != nil {
		return "", err
	}
	plan.sourceDeclaration = decl
	targetSHA, err := resolveReleaseTarget(ctx, g, opts.Target)
	if err != nil {
		return "", err
	}
	// The caller's expectation is held before the target declaration is
	// read: a mismatched --expect-target is a target mismatch even when the
	// declaration at that commit is unparsable or refused.
	if opts.ExpectTarget != "" && targetSHA != opts.ExpectTarget {
		return "", fmt.Errorf("%w: target %s is %s, expected %s", ErrTargetMismatch, opts.Target, targetSHA, opts.ExpectTarget)
	}
	integration, source, err := loadTargetIntegrationBranch(ctx, g, targetSHA)
	if err != nil {
		return "", err
	}
	plan.targetIntegration, plan.targetDeclarationSource = integration, source
	if len(opts.IntegrationConfig) == 0 {
		opts.IntegrationConfig = integration
	}
	return targetSHA, nil
}

// checkTargetSHA holds the resolved target commit to the one a release read
// its gating declaration from, if any, and to the caller's expectation.
func checkTargetSHA(target, tsha, releaseTargetSHA, expect string) error {
	if releaseTargetSHA != "" && tsha != releaseTargetSHA {
		return fmt.Errorf("%w: release target %s moved from %s to %s while the plan was resolved", ErrTargetMismatch, target, releaseTargetSHA, tsha)
	}
	if expect != "" && tsha != expect {
		return fmt.Errorf("%w: target %s is %s, expected %s", ErrTargetMismatch, target, tsha, expect)
	}
	return nil
}

// resolveReleaseTarget reads the commit of a release's explicit target, whose
// declaration gates the release.
func resolveReleaseTarget(ctx context.Context, g gitRepo, target string) (string, error) {
	target = strings.TrimSpace(target)
	if target == "" {
		return "", ErrReleaseNeedsTarget
	}
	if err := gitcmd.SanitizeBranchName(target); err != nil {
		return "", fmt.Errorf("invalid --target: %w", err)
	}
	sha, ok, err := g.revParse(ctx, target)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("target ref not found: %s", target)
	}
	return sha, nil
}

// requireRemoteReleaseRef holds a remote release source to the
// remote-tracking ref it claims to be.
func requireRemoteReleaseRef(ctx context.Context, g gitRepo, plan TargetPlan) error {
	if plan.ReleaseCandidate && (plan.Remote != "origin" || plan.Branch != "origin/"+plan.Integration.Name || plan.Target != plan.DefaultRef) {
		return fmt.Errorf("--release-candidate requires the origin integration ref and origin default target")
	}
	if !plan.releasesRemoteRef() {
		return nil
	}
	// A remote release source skips the HEAD and upstream rows, so it must
	// really be the remote-tracking ref: a local branch spelled
	// "origin/develop" would shadow it in rev-parse and be promoted
	// without ever having been pushed.
	remoteSHA, ok, err := g.revParse(ctx, "refs/remotes/"+plan.Branch)
	if err != nil {
		return err
	}
	expected := plan.BranchSHA
	if plan.ReleaseCandidate {
		expected = plan.SourceTip
	}
	if !ok || remoteSHA != expected {
		return fmt.Errorf("release source %s does not resolve to refs/remotes/%s; a local branch with that name shadows it", plan.Branch, plan.Branch)
	}
	return nil
}

func resolveDefaultTarget(ctx context.Context, g gitRepo, opts CheckOptions, integ Resolution, remote string) (string, error) {
	if !integ.Participates {
		return "", fmt.Errorf("no integration branch; pass --target")
	}
	if remote == "" {
		return integ.Name, nil
	}
	target := remote + "/" + integ.Name
	_, ok, err := g.revParse(ctx, target)
	if err != nil {
		return "", err
	}
	if !ok {
		if opts.NoFetch {
			return "", fmt.Errorf("no local ref for %s — run without --no-fetch once to fetch it", target)
		}
		return integ.Name, nil
	}
	return target, nil
}

func planFetchDefault(ctx context.Context, g gitRepo, remote string, plan *TargetPlan, opts CheckOptions) error {
	if remote == "" {
		return nil
	}
	if opts.NoFetch {
		def, ok, err := g.symbolicRef(ctx, "refs/remotes/"+remote+"/HEAD")
		if err != nil {
			return err
		}
		if ok {
			plan.DefaultRef = def
		}
		return nil
	}
	if err := g.fetchPruneForPlan(ctx, remote, opts.pinnedRun); err != nil {
		return err
	}
	def, ok, err := g.symbolicRef(ctx, "refs/remotes/"+remote+"/HEAD")
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%s/HEAD is missing; cannot detect the default branch", remote)
	}
	plan.DefaultRef = def
	return nil
}

func detectRemote(ctx context.Context, g gitRepo, branch string) (string, error) {
	configured, err := g.branchRemote(ctx, branch)
	if err != nil {
		return "", err
	}
	if configured != "" && configured != "." {
		return configured, nil
	}
	remotes, err := g.remotes(ctx)
	if err != nil {
		return "", err
	}
	if isRemoteName("origin", remotes) {
		return "origin", nil
	}
	if len(remotes) == 1 {
		return remotes[0], nil
	}
	if len(remotes) == 0 {
		return "", fmt.Errorf("no remote configured")
	}
	return "", fmt.Errorf("cannot detect which remote to use")
}

func validateTarget(plan TargetPlan, target string, opts CheckOptions) error {
	if opts.Hotfix {
		// None of the rules below apply: requireHotfixLanding judges the
		// target once its commit is pinned.
		return nil
	}
	if opts.DirectToDefault && opts.Release {
		return fmt.Errorf("--direct-to-default and --release cannot be combined")
	}
	if !plan.Integration.Participates {
		if target != plan.DefaultRef || !opts.DirectToDefault {
			if plan.DefaultRef == "" {
				return fmt.Errorf("no integration branch; pass --target <default> --direct-to-default")
			}
			return fmt.Errorf("no integration branch; pass --target %s --direct-to-default", plan.DefaultRef)
		}
		return nil
	}
	integRef := plan.Integration.Name
	if plan.Remote != "" {
		integRef = plan.Remote + "/" + plan.Integration.Name
	}
	switch target {
	case integRef, plan.Integration.Name:
		if opts.Release || (opts.DirectToDefault && !integrationIsDefault(plan)) {
			return fmt.Errorf("do not use --direct-to-default/--release against the integration branch")
		}
	case plan.DefaultRef:
		if !opts.Release {
			return fmt.Errorf("promoting onto the default branch requires --release")
		}
		if plan.Branch != plan.Integration.Name && plan.Branch != integRef {
			return fmt.Errorf("release promotion must start from %s", integRef)
		}
	default:
		return fmt.Errorf("target must be the integration branch (%s) or the default branch (%s)", integRef, plan.DefaultRef)
	}
	return nil
}

func integrationIsDefault(plan TargetPlan) bool {
	if plan.DefaultRef == "" || plan.Integration.Name == "" {
		return false
	}
	remotes := []string(nil)
	if plan.Remote != "" {
		remotes = []string{plan.Remote}
	}
	return plan.Integration.Name == NormalizeName(plan.DefaultRef, remotes)
}
