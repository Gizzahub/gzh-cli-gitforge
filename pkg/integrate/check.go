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

const (
	checkPass = "PASS"
	checkFail = "FAIL"
	checkWarn = "WARN"
	checkSkip = "SKIP"
)

// gateModeNone is the only gate mode recorded in CheckReport.GateMode and the
// readiness provenance row: gz-git builds, executes, and lints no repository
// code, and the git checks alone decide readiness. Repository verification
// belongs to the task runtime, which runs it before gz-git is called. The
// former contract-v1 mode is removed.
const gateModeNone = "none"

// CheckOptions configures a read-only readiness check.
type CheckOptions struct {
	RepoPath        string
	Branch          string
	Target          string
	DirectToDefault bool
	Release         bool
	// ReleaseCandidate promotes ExpectSource even if the integration ref has
	// advanced, after proving the candidate remains in its history.
	ReleaseCandidate bool
	// Hotfix lands a task branch on the default branch without a release, under
	// the conditions in hotfix.go.
	Hotfix            bool
	IntegrationConfig []string
	// ControllerConfig is an explicit devbox/controller file. It is never
	// discovered from ancestors and never inherits repository readiness.
	ControllerConfig string
	// NoFetch skips git fetch of the remote before resolving the target.
	// The target is resolved from the local remote-tracking ref; when that
	// ref is absent the check fails instead of falling back to a stale
	// local integration branch.
	NoFetch bool
	// ExpectSource is the full commit the caller approved. When set, the
	// source is read after the fetch and must be exactly this commit, so the
	// SHA compared is the SHA every check row examines.
	ExpectSource string
	// ExpectTarget is the full destination commit the caller approved. It is
	// intentionally separate from ExpectSource: an immutable request names a
	// source/target pair and must never silently adopt a newer target tip.
	ExpectTarget string
	// requireConfirmedTarget is Run-only; standalone Check keeps heuristic WARNs.
	requireConfirmedTarget bool
	pinnedRun              bool
	// gateOnDefaultBranchDeclaration is set by Check for an integration that
	// takes its integration branch from the repository declaration: the value
	// committed on the default branch then gates it (gate_declaration.go).
	gateOnDefaultBranchDeclaration bool
}

// CheckItem is one readiness row.
type CheckItem struct {
	Name   string
	Status string
	Detail string
}

// CheckReport is the readiness answer. It never pushes or reclaims.
type CheckReport struct {
	Ready     bool
	Plan      TargetPlan
	Items     []CheckItem
	Failures  int
	Warnings  int
	RootFacts []string
	// GateMode is the readiness provenance mode; always gateModeNone.
	GateMode   string
	Controller *controllerBinding
	// Declaration is the repository-root declaration the check applied. A
	// release reads it from the release source commit (Declaration.Commit),
	// though its integrationBranch does not gate the release (see
	// release_declaration.go); any other check reads the working tree, and
	// its integrationBranch does not gate either when the default branch
	// commits one (gate_declaration.go).
	Declaration config.TaskPatternDecl
}

// Check answers whether the branch can land on the target.
func Check(ctx context.Context, exec *gitcmd.Executor, opts CheckOptions) (report *CheckReport, err error) {
	if exec == nil {
		return nil, fmt.Errorf("git executor is nil")
	}
	if err := validateCheckOptions(&opts); err != nil {
		return nil, err
	}
	g, root, err := openCheckRepo(ctx, exec, opts.RepoPath)
	if err != nil {
		return nil, err
	}
	g.isolatedJudgment = opts.ReleaseCandidate

	repositoryTarget := strings.TrimSpace(opts.ControllerConfig) == "" && len(opts.IntegrationConfig) == 0
	controller, err := resolveCheckController(ctx, g, &opts)
	if err != nil {
		return nil, err
	}
	// A release reads its declaration after the fetch, at the source commit
	// (resolveTarget); only an integration reads the working tree up front.
	// Its integrationBranch picks the default target; the value committed on
	// the default branch then gates the integration.
	var decl config.TaskPatternDecl
	if opts.Release {
		if strings.TrimSpace(opts.Target) == "" {
			return nil, ErrReleaseNeedsTarget
		}
	} else {
		if decl, err = config.LoadRepoRootTaskPattern(root); err != nil {
			return nil, err
		}
		if len(opts.IntegrationConfig) == 0 {
			opts.IntegrationConfig = decl.IntegrationBranch
		}
		opts.gateOnDefaultBranchDeclaration = repositoryTarget
	}

	preflight, err := preflightTargetRef(ctx, g, exec, opts, controller)
	if err != nil {
		return nil, err
	}
	plan, err := resolveTarget(ctx, g, exec, opts)
	if err != nil {
		return nil, err
	}
	decl, err = validateOwnedCheckPlan(ctx, g, root, preflight, plan, controller, decl, repositoryTarget)
	if err != nil {
		return nil, err
	}

	report = &CheckReport{Plan: plan, Controller: controller, Declaration: decl}
	add := func(item CheckItem) {
		report.Items = append(report.Items, item)
		switch item.Status {
		case checkFail:
			report.Failures++
		case checkWarn:
			report.Warnings++
		}
	}
	addIntegrationTargetWarning(plan, add)
	addGateDeclarationWarning(plan, add)

	freshness := checkFreshness(ctx, g, plan)
	add(freshness)
	if freshness.Status == checkFail {
		// Freshness is a cheap prerequisite for every check below; a stale
		// source must be refreshed before anything else is worth reporting.
		report.Ready = false
		return report, nil
	}

	_, mergeItem := checkMergeTree(ctx, g, plan)
	add(mergeItem)
	for _, item := range checkOtherBranches(ctx, g, plan) {
		add(item)
	}
	add(checkWorkingTree(ctx, g, plan))
	add(checkPushed(ctx, g, plan))

	report.GateMode = gateModeNone
	add(CheckItem{Name: "readiness contract", Status: checkPass, Detail: "none declared; gz-git runs no repository code, git checks decide readiness"})
	// Standalone Check refreshes before reporting readiness. A pinned
	// integration Run has already fetched the exact pair and refreshes
	// again in revalidateRunPair immediately before the leased write.
	// Check the local pair here without an intervening third fetch.
	localOnly := opts.NoFetch || opts.pinnedRun && report.Failures == 0
	if _, _, _, err := revalidateCheckedRefsForExpectedTarget(ctx, g, report, localOnly, opts.ExpectTarget); err != nil {
		if opts.ExpectTarget != "" && errors.Is(err, ErrTargetMismatch) {
			return report, err
		}
		add(CheckItem{Name: "post-gate freshness", Status: checkFail, Detail: err.Error()})
	} else {
		add(CheckItem{Name: "post-gate freshness", Status: checkPass, Detail: "source and target unchanged"})
	}
	report.Ready = report.Failures == 0
	return report, nil
}

func validateCheckOptions(opts *CheckOptions) error {
	if err := normalizeExpectedApprovals(opts); err != nil {
		return err
	}
	if opts.ReleaseCandidate && (!opts.Release || opts.ExpectSource == "" || opts.ExpectTarget == "" || !opts.NoFetch || opts.Hotfix || opts.ControllerConfig != "") {
		return fmt.Errorf("--release-candidate requires --release, --source, a pinned --target and --no-fetch without --hotfix or --controller-config")
	}
	return validateHotfixOptions(*opts)
}

// openCheckRepo binds the executor to the requested repository path and
// returns the handle rooted at the discovered toplevel. Check calls it only
// after its argument validation so repo-inspection errors surface in the
// same order as before the extraction.
func openCheckRepo(ctx context.Context, exec *gitcmd.Executor, repoPath string) (gitRepo, string, error) {
	dir := strings.TrimSpace(repoPath)
	if dir == "" {
		dir = "."
	}
	g := newGitRepo(exec, dir)
	root, err := g.toplevel(ctx)
	if err != nil {
		return gitRepo{}, "", err
	}
	if root == "" {
		return gitRepo{}, "", fmt.Errorf("git worktree root is empty")
	}
	g.dir = root
	return g, root, nil
}

func resolveCheckController(ctx context.Context, g gitRepo, opts *CheckOptions) (*controllerBinding, error) {
	if strings.TrimSpace(opts.ControllerConfig) == "" {
		return nil, nil //nolint:nilnil // an omitted optional controller has no binding
	}
	branch := opts.Branch
	if branch == "" {
		var err error
		branch, err = g.currentBranch(ctx)
		if err != nil {
			return nil, err
		}
	}
	controller, err := resolveController(ctx, g, opts.ControllerConfig, branch)
	if err != nil {
		return nil, err
	}
	opts.IntegrationConfig = append([]string(nil), controller.Integration...)
	controllerTarget := targetBranchName(opts.Target, controller.Remote)
	if opts.Target != "" && controllerTarget != controller.Integration[0] {
		return nil, fmt.Errorf("--target must equal controller integration branch %s", controller.Integration[0])
	}
	// The controller is authoritative: a spelling such as origin/develop
	// selects its declared branch, never a same-named repository setting.
	if opts.Target != "" {
		opts.Target = controller.Remote + "/" + controller.Integration[0]
	}
	return controller, nil
}

func checkFreshness(ctx context.Context, g gitRepo, plan TargetPlan) CheckItem {
	mb, err := g.mergeBase(ctx, plan.BranchSHA, plan.TargetSHA)
	if err != nil {
		return CheckItem{Name: "freshness", Status: checkFail, Detail: err.Error()}
	}
	if mb == plan.TargetSHA {
		return CheckItem{Name: "freshness", Status: checkPass, Detail: "based on " + plan.Target + " tip"}
	}
	n, err := g.revCount(ctx, mb+".."+plan.TargetSHA)
	if err != nil {
		return CheckItem{Name: "freshness", Status: checkFail, Detail: err.Error()}
	}
	return CheckItem{Name: "freshness", Status: checkFail, Detail: fmt.Sprintf("%d commits behind %s — git rebase %s", n, plan.Target, plan.Target)}
}

func checkMergeTree(ctx context.Context, g gitRepo, plan TargetPlan) (clean bool, item CheckItem) {
	ok, err := g.mergeTreeClean(ctx, plan.TargetSHA, plan.BranchSHA)
	if err != nil {
		return false, CheckItem{Name: "merge-tree", Status: checkFail, Detail: err.Error()}
	}
	if ok {
		return true, CheckItem{Name: "merge-tree", Status: checkPass, Detail: "no conflict with " + plan.Target}
	}
	return false, CheckItem{Name: "merge-tree", Status: checkFail, Detail: "conflicts with " + plan.Target}
}

func checkOtherBranches(ctx context.Context, g gitRepo, plan TargetPlan) []CheckItem {
	if plan.Remote == "" {
		return []CheckItem{{Name: "cross-merge", Status: checkPass, Detail: "no remote branches to compare"}}
	}
	// Query the graph once for the divergent tips. The object IDs and
	// names come from the same listing, without resolving short names again.
	raw, err := g.output(ctx, "for-each-ref", "--format=%(refname:short)%09%(objectname)", "--no-merged="+plan.BranchSHA, "--no-contains="+plan.BranchSHA, "refs/remotes/"+plan.Remote)
	if err != nil {
		return []CheckItem{{Name: "cross-merge", Status: checkWarn, Detail: err.Error()}}
	}
	var items []CheckItem
	var names, tips []string
	for _, line := range splitNonEmpty(raw) {
		other, sha, ok := strings.Cut(line, "\t")
		if !ok || sha == "" {
			return []CheckItem{{Name: "cross-merge", Status: checkWarn, Detail: "invalid ref listing"}}
		}
		if other == plan.Target || other == plan.DefaultRef || other == plan.Remote || other == plan.Remote+"/HEAD" {
			continue
		}
		names = append(names, other)
		tips = append(tips, sha)
	}
	results := g.crossMergeResults(ctx, plan.BranchSHA, tips)
	for i, other := range names {
		clean, err := results[tips[i]].clean, results[tips[i]].err
		if err != nil {
			items = append(items, CheckItem{Name: "cross-merge " + other, Status: checkWarn, Detail: err.Error()})
			continue
		}
		if clean {
			items = append(items, CheckItem{Name: "cross-merge " + other, Status: checkPass, Detail: "no conflict"})
			continue
		}
		items = append(items, CheckItem{Name: "cross-merge " + other, Status: checkWarn, Detail: "cross conflict"})
	}
	if len(names) == 0 {
		return []CheckItem{{Name: "cross-merge", Status: checkPass, Detail: "no other open branches"}}
	}
	return items
}

func checkWorkingTree(ctx context.Context, g gitRepo, plan TargetPlan) CheckItem {
	// A remote release source is never checked out, but the checkout still
	// has to be clean: run fast-forwards the target worktree after the push.
	if plan.HeadSHA != plan.BranchSHA && !plan.releasesRemoteRef() {
		return CheckItem{Name: "working-tree", Status: checkFail, Detail: "HEAD is not the branch"}
	}
	out, err := g.porcelain(ctx)
	if err != nil {
		return CheckItem{Name: "working-tree", Status: checkFail, Detail: err.Error()}
	}
	if strings.TrimSpace(out) != "" {
		return CheckItem{Name: "working-tree", Status: checkFail, Detail: "uncommitted changes"}
	}
	return CheckItem{Name: "working-tree", Status: checkPass, Detail: "clean"}
}

func checkPushed(ctx context.Context, g gitRepo, plan TargetPlan) CheckItem {
	if plan.releasesRemoteRef() {
		return CheckItem{Name: "push", Status: checkPass, Detail: plan.Branch + " is the remote ref"}
	}
	upstream, hasUpstream, err := g.upstreamName(ctx, plan.Branch)
	if err != nil {
		return CheckItem{Name: "upstream", Status: checkFail, Detail: err.Error()}
	}
	if hasUpstream {
		remotes, remotesErr := g.remotes(ctx)
		if remotesErr != nil {
			return CheckItem{Name: "upstream", Status: checkFail, Detail: remotesErr.Error()}
		}
		if UpstreamTargetsIntegration(plan.Branch, upstream, plan.Integration, remotes) {
			remote := plan.Remote
			if remote == "" {
				remote = "origin"
			}
			taskRef := remote + "/" + plan.Branch
			_, taskRefExists, taskRefErr := g.revParse(ctx, taskRef)
			if taskRefErr != nil {
				return CheckItem{Name: "upstream", Status: checkFail, Detail: taskRefErr.Error()}
			}
			remediation := fmt.Sprintf("git push --set-upstream %s HEAD:refs/heads/%s", remote, plan.Branch)
			if taskRefExists {
				remediation = fmt.Sprintf("git branch --set-upstream-to=%s %s", taskRef, plan.Branch)
			}
			return CheckItem{
				Name:   "upstream",
				Status: checkFail,
				Detail: fmt.Sprintf("%s targets integration branch %s — %s", upstream, plan.Integration.Name, remediation),
			}
		}
	}

	up, ok, err := g.upstreamSHA(ctx, plan.Branch)
	if err != nil {
		return CheckItem{Name: "push", Status: checkFail, Detail: err.Error()}
	}
	if !ok {
		remote := plan.Remote
		if remote == "" {
			remote = "origin"
		}
		return CheckItem{Name: "push", Status: checkFail, Detail: fmt.Sprintf("no upstream — git push -u %s %s", remote, plan.Branch)}
	}
	if up != plan.BranchSHA {
		return CheckItem{Name: "push", Status: checkFail, Detail: "upstream differs — git push"}
	}
	return CheckItem{Name: "push", Status: checkPass, Detail: "pushed"}
}

// FormatCheck renders the readiness report.
func FormatCheck(r *CheckReport) string {
	if r == nil {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "integrate run: %s  (target=%s", r.Plan.Branch, r.Plan.Target)
	if r.Plan.DefaultRef != "" {
		fmt.Fprintf(&b, ", default=%s", r.Plan.DefaultRef)
	}
	if r.Plan.Integration.Participates {
		fmt.Fprintf(&b, ", integration=%s", formatIntegrationResolution(r.Plan.Integration))
	}
	b.WriteString(")\n\n")
	for _, item := range r.Items {
		fmt.Fprintf(&b, "  %s  %s — %s\n", item.Status, item.Name, item.Detail)
	}
	if r.Declaration.Commit != "" {
		fmt.Fprintf(&b, "  INFO  declaration — %s at release source commit %s; integrationBranch source=%s, target=%s (from %s at target commit %s, gates the release)\n",
			declarationSourceLabel(r.Declaration), config.ShortCommit(r.Declaration.Commit),
			formatDeclaredBranches(r.Declaration.IntegrationBranch), formatDeclaredBranches(r.Plan.targetIntegration),
			targetDeclarationLabel(r.Plan.targetDeclarationSource), config.ShortCommit(r.Plan.TargetSHA))
	} else if gate := gateDeclarationLabel(r.Plan); gate != "" {
		fmt.Fprintf(&b, "  INFO  declaration — working tree declares integrationBranch %s; %s gates the integration\n",
			formatDeclaredBranches(r.Declaration.IntegrationBranch), gate)
	}
	if r.GateMode != "" {
		fmt.Fprintf(&b, "  INFO  readiness provenance — mode=%s source=%s target=%s\n", r.GateMode, r.Plan.BranchSHA, r.Plan.TargetSHA)
	}
	b.WriteByte('\n')
	if r.Ready {
		fmt.Fprintf(&b, "READY to integrate into %s — %d warning(s)\n", r.Plan.Target, r.Warnings)
	} else {
		fmt.Fprintf(&b, "NOT READY — %d failure(s), %d warning(s)\n", r.Failures, r.Warnings)
	}
	return b.String()
}

func declarationSourceLabel(decl config.TaskPatternDecl) string {
	if decl.Source == "" {
		return "no .gz-git declaration"
	}
	return decl.Source
}

func targetDeclarationLabel(source string) string {
	if source == "" {
		return "no .gz-git declaration"
	}
	return source
}

func formatDeclaredBranches(branches config.BranchList) string {
	if len(branches) == 0 {
		return "(none)"
	}
	return strings.Join(branches, ",")
}

func formatIntegrationResolution(integration Resolution) string {
	source := integration.Source
	if source == SourceHeuristic {
		source += ": remote HEAD"
	}
	return fmt.Sprintf("%s (%s)", integration.Name, source)
}

func addIntegrationTargetWarning(plan TargetPlan, add func(CheckItem)) {
	if plan.Integration.Source != SourceHeuristic {
		return
	}
	add(CheckItem{
		Name:   "integration target",
		Status: checkWarn,
		Detail: fmt.Sprintf("%s is inferred from the remote HEAD; integrate run requires --target %s --direct-to-default, branch.integrationBranch, or --controller-config", plan.Integration.Name, plan.Integration.Name),
	})
}
