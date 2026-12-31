// Copyright (c) 2025 Gizzahub
// SPDX-License-Identifier: MIT

package repository

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/gizzahub/gzh-cli-gitforge/internal/gitcmd"
)

// BulkSwitch scans for repositories and switches their branches in parallel.
func (c *client) BulkSwitch(ctx context.Context, opts BulkSwitchOptions) (*BulkSwitchResult, error) {
	startTime := time.Now()

	if err := validateSwitchTarget(opts); err != nil {
		return nil, err
	}

	// Initialize common settings
	common, err := initializeBulkOperation(
		opts.Directory,
		opts.Parallel,
		opts.MaxDepth,
		opts.IncludeSubmodules,
		opts.IncludePattern,
		opts.ExcludePattern,
		opts.Selection,
		opts.Logger,
	)
	if err != nil {
		return nil, err
	}

	// Update opts with initialized values
	opts.Directory = common.Directory
	opts.Parallel = common.Parallel
	opts.MaxDepth = common.MaxDepth
	opts.Logger = common.Logger

	// Scan and filter repositories
	filteredRepos, totalScanned, err := c.scanAndFilterRepositories(ctx, common)
	if err != nil {
		return nil, err
	}

	// Handle empty result
	if len(filteredRepos) == 0 {
		return &BulkSwitchResult{
			TotalScanned:   totalScanned,
			TotalProcessed: 0,
			Repositories:   []RepositorySwitchResult{},
			Duration:       time.Since(startTime),
			Summary:        map[string]int{},
			TargetBranch:   opts.Branch,
		}, nil
	}

	// Process repositories in parallel
	results, err := c.processSwitchRepositories(ctx, opts.Directory, filteredRepos, opts, common.Logger)
	if err != nil {
		return nil, fmt.Errorf("failed to process repositories: %w", err)
	}

	// Calculate summary
	summary := calculateSwitchSummary(results)

	return &BulkSwitchResult{
		TotalScanned:   totalScanned,
		TotalProcessed: len(filteredRepos),
		Repositories:   results,
		Duration:       time.Since(startTime),
		Summary:        summary,
		TargetBranch:   opts.Branch,
	}, nil
}

// processSwitchRepositories processes repositories in parallel for branch switching.
func (c *client) processSwitchRepositories(ctx context.Context, rootDir string, repos []string, opts BulkSwitchOptions, logger Logger) ([]RepositorySwitchResult, error) {
	results := make([]RepositorySwitchResult, len(repos))

	// Create error group with concurrency limit
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(opts.Parallel)

	for i, repoPath := range repos {
		g.Go(func() error {
			// Call progress callback
			if opts.ProgressCallback != nil {
				opts.ProgressCallback(i+1, len(repos), repoPath)
			}

			result := c.processSwitchRepository(gctx, rootDir, repoPath, opts, logger)
			results[i] = result

			return nil // Don't fail entire operation on single repo error
		})
	}

	if err := g.Wait(); err != nil {
		return nil, err
	}

	return results, nil
}

// processSwitchRepository processes a single repository branch switch.
func (c *client) processSwitchRepository(ctx context.Context, rootDir, repoPath string, opts BulkSwitchOptions, logger Logger) RepositorySwitchResult {
	startTime := time.Now()

	result := RepositorySwitchResult{
		Path:         repoPath,
		RelativePath: getRelativePath(rootDir, repoPath),
		Duration:     0,
	}

	// Open repository
	repo, err := c.Open(ctx, repoPath)
	if err != nil {
		result.Status = StatusError
		result.Message = "Failed to open repository"
		result.Error = err
		result.Duration = time.Since(startTime)
		return result
	}

	// Get repository info
	info, err := c.GetInfo(ctx, repo)
	if err != nil {
		result.Status = StatusError
		result.Message = "Failed to get repository info"
		result.Error = err
		result.Duration = time.Since(startTime)
		return result
	}

	result.PreviousBranch = info.Branch
	result.CurrentBranch = info.Branch
	result.RemoteURL = info.RemoteURL

	target := opts.Branch
	if opts.ResolveBranch != nil {
		var skipped bool
		if target, skipped = c.resolveSwitchTarget(ctx, repoPath, opts, &result); skipped {
			result.Duration = time.Since(startTime)
			logger.Info("not switching repository", "path", result.RelativePath, "status", result.Status, "reason", result.Message)
			return result
		}
	}
	result.TargetBranch = target

	// Check if already on target branch
	if info.Branch == target {
		result.Status = StatusAlreadyOnBranch
		result.Message = fmt.Sprintf("Already on branch '%s'", target)
		result.Duration = time.Since(startTime)
		logger.Info("already on target branch", "path", result.RelativePath, "branch", target)
		return result
	}

	// Get repository status
	status, err := c.GetStatus(ctx, repo)
	if err != nil {
		result.Status = StatusError
		result.Message = "Failed to get repository status"
		result.Error = err
		result.Duration = time.Since(startTime)
		return result
	}

	// Check for uncommitted changes
	if !status.IsClean && !opts.Force {
		result.Status = StatusDirty
		result.HasUncommittedChanges = true
		// Untracked files are reported separately: the gate above is IsClean, so
		// a repository holding nothing but untracked files reaches here and the
		// tracked count alone would render as "(0 files)".
		uncommittedCount := status.TrackedChangedCount
		untrackedCount := len(status.UntrackedFiles)
		result.Message = fmt.Sprintf("Has uncommitted changes (%d tracked, %d untracked) - skipping",
			uncommittedCount, untrackedCount)
		result.Duration = time.Since(startTime)
		logger.Warn("skipping dirty repository", "path", result.RelativePath,
			"files", uncommittedCount, "untracked", untrackedCount)
		return result
	}

	// Check detailed repository state
	repoState, err := c.checkRepositoryState(ctx, repoPath)
	if err != nil {
		result.Status = StatusError
		result.Message = "Failed to check repository state"
		result.Error = err
		result.Duration = time.Since(startTime)
		return result
	}

	// Handle repositories with ongoing rebase
	if repoState.RebaseInProgress {
		result.Status = StatusRebaseInProgress
		result.Message = "Repository has rebase in progress - skipping"
		result.Error = fmt.Errorf("rebase in progress")
		result.Duration = time.Since(startTime)
		logger.Warn("rebase in progress", "path", result.RelativePath)
		return result
	}

	// Handle repositories with ongoing merge
	if repoState.MergeInProgress {
		result.Status = StatusMergeInProgress
		result.Message = "Repository has merge in progress - skipping"
		result.Error = fmt.Errorf("merge in progress")
		result.Duration = time.Since(startTime)
		logger.Warn("merge in progress", "path", result.RelativePath)
		return result
	}

	// Check if branch exists locally
	branchExists, err := c.branchExistsLocally(ctx, repoPath, target)
	if err != nil {
		result.Status = StatusError
		result.Message = "Failed to check branch existence"
		result.Error = err
		result.Duration = time.Since(startTime)
		return result
	}

	// Check if branch exists on remote (if not local)
	if !branchExists {
		remoteBranchExists, err := c.branchExistsOnRemote(ctx, repoPath, target)
		if err != nil {
			// Just log, don't fail - we'll try to create if needed
			logger.Debug("failed to check remote branch", "path", result.RelativePath, "error", err)
		}

		if !remoteBranchExists && !opts.Create {
			recordBranchNotFound(&result, opts, target)
			result.Duration = time.Since(startTime)
			logger.Warn("branch not found", "path", result.RelativePath, "branch", target)
			return result
		}
	}

	// Dry run - don't actually switch
	if opts.DryRun {
		switch {
		case branchExists:
			result.Status = StatusWouldSwitch
			result.Message = fmt.Sprintf("Would switch from '%s' to '%s'", info.Branch, target)
		case opts.Create:
			result.Status = StatusWouldSwitch
			result.Message = fmt.Sprintf("Would create and switch to '%s'", target)
		default:
			result.Status = StatusWouldSwitch
			result.Message = fmt.Sprintf("Would switch to '%s' (tracking remote)", target)
		}
		result.Duration = time.Since(startTime)
		return result
	}

	// Perform the switch
	var switchErr error
	var created bool

	switch {
	case opts.ResolveBranch != nil:
		switchErr = c.checkoutKeepingIgnored(ctx, repoPath, target, branchExists)
	case branchExists:
		// Switch to existing local branch
		switchErr = c.switchBranch(ctx, repoPath, target)
	case opts.Create:
		// Create new branch from current HEAD
		switchErr = c.createAndSwitchBranch(ctx, repoPath, target)
		created = switchErr == nil
	default:
		// Try to checkout remote tracking branch
		switchErr = c.checkoutRemoteTrackingBranch(ctx, repoPath, target)
	}

	if switchErr != nil {
		result.Status = StatusError
		result.Message = switchFailedMessage(opts, target, switchErr)
		result.Error = switchErr
		result.Duration = time.Since(startTime)
		logger.Error("switch failed", "path", result.RelativePath, "branch", target, "error", switchErr)
		return result
	}

	// Update result
	result.CurrentBranch = target
	if created {
		result.Status = StatusBranchCreated
		result.Message = fmt.Sprintf("Created and switched to branch '%s'", target)
	} else {
		result.Status = StatusSwitched
		result.Message = fmt.Sprintf("Switched from '%s' to '%s'", info.Branch, target)
	}
	result.Duration = time.Since(startTime)

	logger.Info("branch switched", "path", result.RelativePath, "from", info.Branch, "to", target)

	return result
}

// validateSwitchTarget checks the options that name the target branch.
func validateSwitchTarget(opts BulkSwitchOptions) error {
	if opts.ResolveBranch != nil {
		switch {
		case opts.Branch != "":
			return fmt.Errorf("a branch name and per-repository branches are mutually exclusive")
		case len(opts.FromBranches) == 0:
			return fmt.Errorf("per-repository branches require the branches the switch may leave")
		case opts.Create || opts.Force:
			return fmt.Errorf("per-repository branches cannot be combined with create or force")
		}
		return nil
	}
	if len(opts.FromBranches) > 0 {
		return fmt.Errorf("the branches a switch may leave apply only to per-repository branches")
	}
	if opts.Branch == "" {
		return fmt.Errorf("branch name is required")
	}
	// Option-injection defense: the target branch is external (CLI arg) and is
	// passed to `git checkout` as a bare positional in the switch helpers below,
	// so reject values git could read as options (e.g. --upload-pack=…).
	if err := gitcmd.SanitizeBranchName(opts.Branch); err != nil {
		return fmt.Errorf("invalid branch name: %w", err)
	}
	return nil
}

// recordBranchNotFound records a missing target. Creating the branch is only an
// option when the caller named it. A declared branch that is missing is a fault
// to report, not a skip.
func recordBranchNotFound(result *RepositorySwitchResult, opts BulkSwitchOptions, target string) {
	if opts.ResolveBranch != nil {
		result.Status = StatusError
		result.Message = fmt.Sprintf("Branch '%s' not found locally or on origin", target)
		result.Error = fmt.Errorf("branch %q not found", target)
		return
	}
	result.Status = StatusBranchNotFound
	result.Message = fmt.Sprintf("Branch '%s' not found (use --create to create)", target)
}

// switchFailedMessage includes git's reason when each repository resolved its
// own target: an unattended run has only the message to report.
func switchFailedMessage(opts BulkSwitchOptions, target string, err error) string {
	message := fmt.Sprintf("Failed to switch to branch '%s'", target)
	if opts.ResolveBranch != nil {
		message += ": " + err.Error()
	}
	return message
}

// resolveSwitchTarget returns the repository's own target branch. It returns
// true, with the reason recorded in result, when the repository must not move.
func (c *client) resolveSwitchTarget(ctx context.Context, repoPath string, opts BulkSwitchOptions, result *RepositorySwitchResult) (string, bool) {
	fail := func(what string, err error) (string, bool) {
		result.Status = StatusError
		result.Message = fmt.Sprintf("%s: %v", what, err)
		result.Error = err
		return "", true
	}

	gitDir, commonDir, err := c.gitDirs(ctx, repoPath)
	if err != nil {
		return fail("Failed to inspect worktree", err)
	}
	if gitDir != commonDir {
		result.Status = StatusLinkedWorktree
		result.Message = "Linked worktree - skipping"
		return "", true
	}

	current := result.CurrentBranch
	target, resolveErr := opts.ResolveBranch(ctx, repoPath)
	if resolveErr == nil && target == "" {
		result.Status = StatusNoDeclaredBranch
		result.Message = "No declared branch - skipping"
		return "", true
	}
	if resolveErr == nil && target == current {
		return target, false
	}
	// Checked before a resolution failure is reported: a repository the caller
	// excluded by its current branch is not one this run failed on.
	if !slices.Contains(opts.FromBranches, current) {
		result.Status = StatusOtherBranch
		result.TargetBranch = target
		result.Message = fmt.Sprintf("On branch '%s' - skipping", current)
		if current == "" {
			result.Message = "Detached HEAD - skipping"
		}
		return "", true
	}
	if resolveErr != nil {
		return fail("Failed to resolve declared branch", resolveErr)
	}
	// The name comes from file content and reaches `git checkout` as a bare
	// positional, so it gets the same option-injection defense as a CLI value.
	if err := gitcmd.SanitizeBranchName(target); err != nil {
		return fail("Invalid declared branch", err)
	}
	status, operation, err := unfinishedOperation(gitDir)
	if err != nil {
		return fail("Failed to check for an unfinished operation", err)
	}
	if status != "" {
		result.Status = status
		result.TargetBranch = target
		result.Message = fmt.Sprintf("Repository has %s in progress - skipping", operation)
		return "", true
	}
	holder, err := c.worktreeHoldingBranch(ctx, repoPath, target)
	if err != nil {
		return fail("Failed to check worktrees", err)
	}
	if holder != "" {
		result.Status = StatusBranchInUse
		result.TargetBranch = target
		result.Message = fmt.Sprintf("Branch '%s' is in use by worktree %s - skipping", target, holder)
		return "", true
	}
	return target, false
}

// gitDirs returns the git directory of the worktree at repoPath and the one its
// repository shares. They differ in a linked worktree. A submodule has a separate
// git directory but is not linked.
func (c *client) gitDirs(ctx context.Context, repoPath string) (gitDir, commonDir string, err error) {
	// Not --path-format=absolute: before Git 2.31 it is echoed, without an error.
	output, err := c.executor.RunOutput(ctx, repoPath, "rev-parse", "--git-dir", "--git-common-dir")
	if err != nil {
		return "", "", err
	}
	dirs := strings.Split(strings.TrimSpace(output), "\n")
	if len(dirs) != 2 {
		return "", "", fmt.Errorf("unexpected rev-parse output %q", output)
	}
	for i, dir := range dirs {
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(repoPath, dir)
		}
		if dirs[i], err = filepath.Abs(dir); err != nil {
			return "", "", err
		}
	}
	return dirs[0], dirs[1], nil
}

// unfinishedOperation returns the status and name of the git operation that was
// left unfinished in gitDir, or "". Its tree can be clean, and continuing it
// after a switch would apply the rest to the wrong branch.
func unfinishedOperation(gitDir string) (status, name string, err error) {
	for _, op := range []struct{ file, status, name string }{
		{"rebase-merge", StatusRebaseInProgress, "rebase"},
		{"rebase-apply", StatusRebaseInProgress, "rebase"},
		{"MERGE_HEAD", StatusMergeInProgress, "merge"},
		{"CHERRY_PICK_HEAD", StatusOperationInProgress, "cherry-pick"},
		{"REVERT_HEAD", StatusOperationInProgress, "revert"},
		{"sequencer", StatusOperationInProgress, "cherry-pick or revert"},
		{"BISECT_START", StatusOperationInProgress, "bisect"},
	} {
		_, err := os.Stat(filepath.Join(gitDir, op.file))
		if err == nil {
			return op.status, op.name, nil
		}
		if !os.IsNotExist(err) {
			return "", "", err
		}
	}
	return "", "", nil
}

// worktreeHoldingBranch returns the path of a linked worktree that has branch
// checked out, or is rebasing or bisecting it, or "". repoPath must be the main
// worktree. A worktree whose directory is gone still counts, because git refuses
// the checkout until it is pruned.
func (c *client) worktreeHoldingBranch(ctx context.Context, repoPath, branch string) (string, error) {
	gitDirs, err := worktreeGitDirs(ctx, c.executor, repoPath)
	if err != nil {
		return "", err
	}
	for _, gitDir := range gitDirs[1:] { // the first is the main worktree
		head, err := headBranch(ctx, c.executor, repoPath, gitDir)
		if err != nil {
			return "", err
		}
		recorded, err := operationBranches(gitDir)
		if err != nil {
			return "", err
		}
		if !nameMatcher(append(recorded, head))(branch) {
			continue
		}
		link, err := os.ReadFile(filepath.Join(gitDir, "gitdir")) // #nosec G304 -- a fixed name in the git directory.
		if err != nil {
			return "", err
		}
		path := filepath.Dir(strings.TrimSpace(string(link)))
		if !filepath.IsAbs(path) {
			path = filepath.Join(gitDir, path)
		}
		return path, nil
	}
	return "", nil
}

// checkoutKeepingIgnored switches to a branch and fails instead of replacing an
// ignored file the target tracks. Git overwrites ignored files by default,
// which would lose local-only content in an unattended run.
func (c *client) checkoutKeepingIgnored(ctx context.Context, repoPath, branch string, local bool) error {
	args := []string{"checkout", "--no-overwrite-ignore", branch, "--"}
	if !local {
		args = []string{"checkout", "--no-overwrite-ignore", "--track", "origin/" + branch, "--"}
	}
	result, err := c.executor.Run(ctx, repoPath, args...)
	if err != nil {
		return err
	}
	if result.ExitCode != 0 {
		return fmt.Errorf("checkout failed: %s", strings.TrimSpace(result.Stderr))
	}
	return nil
}

// branchExistsLocally checks if a branch exists locally.
//
//nolint:unparam // error return is intentional for future extensibility and consistent interface
func (c *client) branchExistsLocally(ctx context.Context, repoPath, branch string) (bool, error) {
	result, err := c.executor.Run(ctx, repoPath, "rev-parse", "--verify", fmt.Sprintf("refs/heads/%s", branch))
	if err != nil {
		return false, nil //nolint:nilerr // executor error means branch doesn't exist; not a real error
	}
	return result.ExitCode == 0, nil
}

// branchExistsOnRemote checks if a branch exists on the remote.
//
//nolint:unparam // error return is intentional for future extensibility and consistent interface
func (c *client) branchExistsOnRemote(ctx context.Context, repoPath, branch string) (bool, error) {
	// First try origin
	result, err := c.executor.Run(ctx, repoPath, "rev-parse", "--verify", fmt.Sprintf("refs/remotes/origin/%s", branch))
	if err != nil {
		return false, nil //nolint:nilerr // executor error means branch doesn't exist on remote; not a real error
	}
	return result.ExitCode == 0, nil
}

// switchBranch switches to an existing local branch.
func (c *client) switchBranch(ctx context.Context, repoPath, branch string) error {
	result, err := c.executor.Run(ctx, repoPath, "checkout", branch)
	if err != nil {
		return err
	}
	if result.ExitCode != 0 {
		return fmt.Errorf("checkout failed: %s", strings.TrimSpace(result.Stderr))
	}
	return nil
}

// createAndSwitchBranch creates a new branch and switches to it.
func (c *client) createAndSwitchBranch(ctx context.Context, repoPath, branch string) error {
	result, err := c.executor.Run(ctx, repoPath, "checkout", "-b", branch)
	if err != nil {
		return err
	}
	if result.ExitCode != 0 {
		return fmt.Errorf("checkout -b failed: %s", strings.TrimSpace(result.Stderr))
	}
	return nil
}

// checkoutRemoteTrackingBranch checks out a remote tracking branch.
func (c *client) checkoutRemoteTrackingBranch(ctx context.Context, repoPath, branch string) error {
	// Try to checkout with tracking
	result, err := c.executor.Run(ctx, repoPath, "checkout", "--track", fmt.Sprintf("origin/%s", branch))
	if err != nil {
		return err
	}
	if result.ExitCode != 0 {
		// Fallback: try simple checkout (git may auto-detect remote)
		result2, err2 := c.executor.Run(ctx, repoPath, "checkout", branch)
		if err2 != nil {
			return err2
		}
		if result2.ExitCode != 0 {
			return fmt.Errorf("checkout failed: %s", strings.TrimSpace(result2.Stderr))
		}
	}
	return nil
}

// calculateSwitchSummary creates a summary of switch results by status.
func calculateSwitchSummary(results []RepositorySwitchResult) map[string]int {
	return calculateSummaryGeneric(results)
}
