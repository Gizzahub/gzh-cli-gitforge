// Copyright (c) 2025 Gizzahub
// SPDX-License-Identifier: MIT

package reposync

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/gizzahub/gzh-cli-gitforge/internal/gitcmd"
	repo "github.com/gizzahub/gzh-cli-gitforge/pkg/repository"
)

// DiagnosticExecutor performs health checks on repositories.
type DiagnosticExecutor struct {
	Client repo.Client
	Logger repo.Logger
}

// CheckHealth performs health diagnostics on multiple repositories.
func (e DiagnosticExecutor) CheckHealth(ctx context.Context, repos []RepoSpec, opts DiagnosticOptions) (*HealthReport, error) {
	startTime := time.Now()

	if opts.FetchTimeout == 0 {
		history := opts.FetchHistory
		opts = DefaultDiagnosticOptions()
		opts.FetchHistory = history
	}

	client := e.Client
	if client == nil {
		client = repo.NewClient()
	}
	logger := e.Logger
	if logger == nil {
		logger = nopGitLogger{}
	}

	parallel := opts.Parallel
	if parallel <= 0 {
		parallel = repo.DefaultForgeParallel
	}

	jobs := make(chan RepoSpec, len(repos))
	results := make(chan RepoHealth, len(repos))

	var wg sync.WaitGroup
	worker := func() {
		defer wg.Done()
		for descriptor := range jobs {
			if ctx.Err() != nil {
				return
			}
			// Notify progress start
			if opts.Progress != nil {
				opts.Progress.OnRepoStart(descriptor)
			}

			health := e.checkOne(ctx, client, logger, descriptor, opts)

			// Notify progress complete
			if opts.Progress != nil {
				opts.Progress.OnRepoComplete(health)
			}

			results <- health
		}
	}

	wg.Add(parallel)
	for i := 0; i < parallel; i++ {
		go worker()
	}

	go func() {
		for _, r := range repos {
			jobs <- r
		}
		close(jobs)
	}()

	go func() {
		wg.Wait()
		close(results)
	}()

	var healthResults []RepoHealth
	for health := range results {
		healthResults = append(healthResults, health)
	}

	report := &HealthReport{
		Results:       healthResults,
		Summary:       calculateSummary(healthResults),
		TotalDuration: time.Since(startTime),
		CheckedAt:     time.Now(),
	}

	return report, nil
}

func (e DiagnosticExecutor) checkOne(ctx context.Context, client repo.Client, logger repo.Logger, descriptor RepoSpec, opts DiagnosticOptions) RepoHealth {
	startTime := time.Now()

	health := RepoHealth{
		Repo:         descriptor,
		HealthStatus: HealthUnreachable,
	}

	// Open repository
	r, err := client.Open(ctx, descriptor.TargetPath)
	if err != nil {
		health.Error = fmt.Errorf("failed to open repository: %w", err)
		health.Duration = time.Since(startTime)
		return health
	}

	refs := newRefReader(r.Path, opts.SkipFetch)
	health.CurrentBranch, health.UpstreamBranch = refs.branches(ctx)

	if !e.fetchRemotes(ctx, client, logger, r, opts, &health) {
		health.Duration = time.Since(startTime)
		return health
	}

	// A fetch can create the tracking ref that was missing before it.
	if health.UpstreamBranch != "" || health.FetchDuration > 0 {
		health.AheadBy, health.BehindBy = refs.aheadBehind(ctx)
	}

	// Check working tree status
	if opts.CheckWorkTree {
		status, err := client.GetStatus(ctx, r)
		if err != nil {
			// Not WorkTreeClean. This used to assume clean, which promoted "the
			// status read failed" to "there is nothing to commit" — the strongest
			// possible claim built on no evidence at all. Every downstream verdict
			// (classifyHealth, the recommendation, the JSON summary) then agreed
			// the repository needed no attention. A single upstream parse defect
			// was enough to make a repository with uncommitted work report as
			// healthy, silently, with exit code 0.
			logger.Warn("failed to check working tree", "repo", descriptor.TargetPath, "error", err)
			health.WorkTreeStatus = WorkTreeUnknown
			health.Error = fmt.Errorf("failed to check working tree: %w", err)
		} else {
			// TrackedChangedCount rather than len(ModifiedFiles)+len(StagedFiles):
			// the sum counted a path that is both staged and modified twice, and
			// missed working-tree-only deletions, which land in DeletedFiles
			// alone and so read as a clean tree.
			health.ModifiedFiles = status.TrackedChangedCount
			health.UntrackedFiles = len(status.UntrackedFiles)
			health.ConflictFiles = len(status.ConflictFiles)

			switch {
			case len(status.ConflictFiles) > 0:
				health.WorkTreeStatus = WorkTreeConflict
			case status.TrackedChangedCount > 0:
				health.WorkTreeStatus = WorkTreeDirty
			default:
				health.WorkTreeStatus = WorkTreeClean
			}
		}
	}

	// Classify divergence
	health.DivergenceType = classifyDivergence(health)

	// Determine overall health status
	health.HealthStatus = classifyHealth(health)

	// Generate recommendation
	if opts.IncludeRecommendations {
		health.Recommendation = generateRecommendation(health)
	}

	health.Duration = time.Since(startTime)
	return health
}

// refReader reads the few refs a health check needs. Client.GetInfo would run
// many more Git commands for details that no health check reports.
type refReader struct {
	executor *gitcmd.Executor
	path     string
}

func newRefReader(path string, localOnly bool) refReader {
	var opts []gitcmd.Option
	if localOnly {
		// In a partial clone, counting commits can download missing objects.
		opts = append(opts, gitcmd.WithEnv([]string{"GIT_NO_LAZY_FETCH=1"}))
	}
	return refReader{executor: gitcmd.NewExecutor(opts...), path: path}
}

// branches returns the current branch and its upstream. Either is empty if there
// is none, as with a detached HEAD.
func (r refReader) branches(ctx context.Context) (current, upstream string) {
	return r.output(ctx, "branch", "--show-current"),
		r.output(ctx, "rev-parse", "--abbrev-ref", "@{upstream}")
}

// output returns what Git prints, or nothing if the command fails.
func (r refReader) output(ctx context.Context, args ...string) string {
	out, err := r.executor.RunOutput(ctx, r.path, args...)
	if err != nil {
		return ""
	}
	return out
}

// aheadBehind compares HEAD with its upstream. Both counts are zero if they
// cannot be compared.
func (r refReader) aheadBehind(ctx context.Context) (ahead, behind int) {
	output, err := r.executor.RunOutput(ctx, r.path, "rev-list", "--left-right", "--count", "HEAD...@{upstream}")
	if err != nil {
		return 0, 0
	}
	if _, err := fmt.Sscan(output, &ahead, &behind); err != nil {
		return 0, 0
	}
	return ahead, behind
}

// fetchRemotes brings the tracking refs up to date and stores the outcome in
// health. SkipFetch and a fetch that may be reused both make it leave the
// remotes alone. It returns false if the remote could not be reached, which
// settles the health of the repository.
func (e DiagnosticExecutor) fetchRemotes(ctx context.Context, client repo.Client, logger repo.Logger, r *repo.Repository, opts DiagnosticOptions, health *RepoHealth) bool {
	if opts.SkipFetch {
		health.NetworkStatus = NetworkOK // Assume OK if not checked
		return true
	}
	if opts.FetchHistory != nil {
		if at, ok := opts.FetchHistory.FetchedAt(r.Path); ok {
			health.ReusedFetchAt = at
			health.NetworkStatus = NetworkOK // Only successful fetches are recorded
			return true
		}
	}

	fetchStart := time.Now()
	networkStatus, fetchErr := e.fetchWithTimeout(ctx, r, opts.FetchTimeout)
	health.FetchDuration = time.Since(fetchStart)
	if networkStatus == NetworkUnreachable && opts.CheckWorkTree {
		// Fetch reads the index, so it also fails in a repository that is
		// broken locally. That says nothing about the remote; the working
		// tree check in checkOne reports the actual cause.
		if _, err := client.GetStatus(ctx, r); err != nil {
			networkStatus = ""
		}
	}
	health.NetworkStatus = networkStatus

	if fetchErr != nil {
		logger.Warn("remote fetch failed", "repo", health.Repo.TargetPath, "error", fetchErr)
		if networkStatus == NetworkTimeout || networkStatus == NetworkUnreachable {
			health.HealthStatus = HealthUnreachable
			health.Error = fetchErr
			health.Recommendation = "Check network connection and remote URL"
			return false
		}
		return true // Continue with stale data
	}

	if opts.FetchHistory != nil {
		// The start time, because the remote may change during the fetch.
		if err := opts.FetchHistory.RecordFetch(r.Path, fetchStart); err != nil {
			logger.Warn("failed to record fetch for reuse", "repo", health.Repo.TargetPath, "error", err)
		}
	}
	return true
}

func (e DiagnosticExecutor) fetchWithTimeout(ctx context.Context, r *repo.Repository, timeout time.Duration) (NetworkStatus, error) {
	fetchCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// LC_ALL=C because the failure is classified by git's English messages.
	// Prompts are off: several repositories are fetched at once, and a prompt
	// nobody answers would only surface as a timeout.
	env := append(repo.NonInteractiveEnv(), "LC_ALL=C")
	executor := gitcmd.NewExecutor(gitcmd.WithTimeout(timeout))
	result, err := executor.RunWithEnv(fetchCtx, r.Path, env, "fetch", "--all", "--prune")
	if err != nil {
		return NetworkUnreachable, fmt.Errorf("fetch failed: %w", err)
	}
	if result.ExitCode == 0 {
		return NetworkOK, nil
	}
	if errors.Is(fetchCtx.Err(), context.DeadlineExceeded) {
		return NetworkTimeout, fmt.Errorf("fetch timeout after %v", timeout)
	}

	detail := strings.TrimSpace(urlUserInfo.ReplaceAllString(result.Stderr, "://***@"))
	if detail == "" && result.Error != nil {
		detail = result.Error.Error()
	}
	if isFetchAuthFailure(result.Stderr) {
		return NetworkAuthFailed, fmt.Errorf("authentication failed: %s", detail)
	}

	return NetworkUnreachable, fmt.Errorf("fetch failed: %s", detail)
}

// urlUserInfo matches the credentials part of a URL. Git masks it in current
// versions; the error text goes to logs and JSON, so it is masked here as well.
var urlUserInfo = regexp.MustCompile(`://[^/\s@]+@`)

// isFetchAuthFailure reports whether a failed fetch reached the server and was
// refused. "Could not read from remote repository" is deliberately not listed:
// ssh ends every failure with it, including a refused connection. "permission
// denied" needs ssh's parenthesis because a read-only .git says it too.
func isFetchAuthFailure(stderr string) bool {
	lower := strings.ToLower(stderr)
	for _, pattern := range []string{
		"authentication failed",
		"permission denied (",
		"could not read username",
		"could not read password",
		"terminal prompts disabled",
		"http basic: access denied",
		"returned error: 403",
	} {
		if strings.Contains(lower, pattern) {
			return true
		}
	}

	return false
}

func classifyDivergence(health RepoHealth) DivergenceType {
	if health.UpstreamBranch == "" {
		return DivergenceNoUpstream
	}

	if health.ConflictFiles > 0 {
		return DivergenceConflict
	}

	ahead := health.AheadBy
	behind := health.BehindBy

	if ahead == 0 && behind == 0 {
		return DivergenceNone
	}

	if ahead > 0 && behind > 0 {
		return DivergenceDiverged
	}

	if behind > 0 {
		return DivergenceFastForward
	}

	if ahead > 0 {
		return DivergenceAhead
	}

	return DivergenceNone
}

func classifyHealth(health RepoHealth) HealthStatus {
	// Unreachable if network failed (timeout, DNS, connection refused)
	if health.NetworkStatus == NetworkTimeout || health.NetworkStatus == NetworkUnreachable {
		return HealthUnreachable
	}

	// Auth failure is a warning (repo may still have usable local data)
	if health.NetworkStatus == NetworkAuthFailed {
		return HealthWarning
	}

	// Error if the working tree could not be read. Placed ahead of every
	// content-based verdict below because those all rest on data we do not have:
	// with no status, "no conflicts" and "not dirty" are absences of evidence,
	// not evidence of absence. Ranked Error rather than Warning because the
	// causes — a corrupt index, a half-written .git — are exactly the states that
	// tend to carry an unfinished merge with them.
	if health.WorkTreeStatus == WorkTreeUnknown {
		return HealthError
	}

	// Error if conflicts exist
	if health.WorkTreeStatus == WorkTreeConflict {
		return HealthError
	}

	// Error if dirty + behind (potential merge conflicts)
	if health.WorkTreeStatus == WorkTreeDirty && health.BehindBy > 0 {
		return HealthError
	}

	// Warning if diverged or behind
	if health.DivergenceType == DivergenceDiverged || health.DivergenceType == DivergenceFastForward {
		return HealthWarning
	}

	// Warning if ahead (unpushed commits)
	if health.DivergenceType == DivergenceAhead {
		return HealthWarning
	}

	// Warning if dirty working tree (uncommitted changes need attention)
	if health.WorkTreeStatus == WorkTreeDirty {
		return HealthWarning
	}

	// Healthy if up-to-date and clean
	return HealthHealthy
}

func generateRecommendation(health RepoHealth) string {
	switch health.HealthStatus {
	case HealthUnreachable:
		return "Check network connection and verify remote URL is accessible"

	case HealthError:
		if health.WorkTreeStatus == WorkTreeUnknown {
			return "Working tree state could not be read. Run 'git status' in the repository to see the underlying error"
		}
		if health.WorkTreeStatus == WorkTreeConflict {
			return "Resolve merge conflicts, then commit or reset"
		}
		if health.WorkTreeStatus == WorkTreeDirty && health.BehindBy > 0 {
			return fmt.Sprintf("Commit or stash %d modified files, then pull %d commits from upstream", health.ModifiedFiles, health.BehindBy)
		}
		return "Manual intervention required"

	case HealthWarning:
		// Auth failure takes priority
		if health.NetworkStatus == NetworkAuthFailed {
			return "Authentication failed: check credentials or token for remote URL"
		}
		// Check divergence-related warnings first
		switch health.DivergenceType {
		case DivergenceFastForward:
			return fmt.Sprintf("Pull %d commits from upstream (fast-forward): gz-git workspace sync --strategy pull", health.BehindBy)
		case DivergenceDiverged:
			return fmt.Sprintf("Diverged: %d ahead, %d behind. Use 'git pull --rebase' or 'git merge' to reconcile", health.AheadBy, health.BehindBy)
		case DivergenceAhead:
			return fmt.Sprintf("Push %d local commits to upstream: gz-git push", health.AheadBy)
		case DivergenceNoUpstream:
			return "No upstream branch configured. Set upstream with: git branch --set-upstream-to=origin/" + health.CurrentBranch
		case DivergenceNone:
			// No divergence — fall through to dirty working tree check below
		case DivergenceConflict:
			return "Resolve merge conflicts, then commit or reset"
		}
		// Check dirty working tree (when divergence is none)
		if health.WorkTreeStatus == WorkTreeDirty {
			if health.UntrackedFiles > 0 && health.ModifiedFiles > 0 {
				return fmt.Sprintf("Uncommitted changes: %d modified, %d untracked files. Commit or stash before syncing", health.ModifiedFiles, health.UntrackedFiles)
			} else if health.ModifiedFiles > 0 {
				return fmt.Sprintf("Uncommitted changes: %d modified files. Commit or stash before syncing", health.ModifiedFiles)
			}
			return "Uncommitted changes detected. Commit or stash before syncing"
		}

	case HealthHealthy:
		return "No action needed, repository is up-to-date"
	}

	return ""
}

func calculateSummary(results []RepoHealth) HealthSummary {
	var summary HealthSummary
	summary.Total = len(results)

	for _, r := range results {
		switch r.HealthStatus {
		case HealthHealthy:
			summary.Healthy++
		case HealthWarning:
			summary.Warning++
		case HealthError:
			summary.Error++
		case HealthUnreachable:
			summary.Unreachable++
		}
	}

	return summary
}
