// Copyright (c) 2025 Gizzahub
// SPDX-License-Identifier: MIT

package workspacecli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"github.com/gizzahub/gzh-cli-gitforge/pkg/config"
	"github.com/gizzahub/gzh-cli-gitforge/pkg/reposync"
)

// ─── Recursive child workspace sync ───────────────────────────────────────────

// recursiveSyncOpts holds settings for recursive child workspace sync.
type recursiveSyncOpts struct {
	MaxDepth int
	Visited  map[string]bool // absolute paths already processed
	// Enclosing holds the config directories of the root and of every child
	// above the one being synced; a child never plans one of them (ISSUE-85).
	Enclosing []string
	Out       io.Writer
	Depth     int
	Strategy  string
	Parallel  int
	DryRun    bool
	// ReadOnly reports that the child was synced under a read-only workspace,
	// so everything its config lists is read-only too.
	ReadOnly bool
	// ReadOnlyPaths is shared by the whole run: a repository one config made
	// read-only stays so when another config lists it as writable.
	ReadOnlyPaths repoPaths
	// ListedPaths is shared by the whole run: every repository synced so far,
	// which no later config may delete as its orphan.
	ListedPaths repoPaths
	// AccessConfigs is shared by the whole run: the configs found so far, whose
	// access declarations bind the repositories of every later one.
	AccessConfigs *[]string
}

// addAccessConfigs registers the configs that are not registered yet.
func (opts recursiveSyncOpts) addAccessConfigs(paths []string) {
	for _, path := range paths {
		if !slices.Contains(*opts.AccessConfigs, path) {
			*opts.AccessConfigs = append(*opts.AccessConfigs, path)
		}
	}
}

// syncChildWorkspaces scans succeeded execution results for child workspaces
// containing .gz-git.yaml and recursively syncs them.
func syncChildWorkspaces(ctx context.Context, result reposync.ExecutionResult, opts recursiveSyncOpts) {
	if opts.ReadOnlyPaths == nil {
		opts.ReadOnlyPaths = make(repoPaths)
	}
	if opts.AccessConfigs == nil {
		opts.AccessConfigs = &[]string{}
	}
	if opts.ListedPaths == nil {
		opts.ListedPaths = make(repoPaths)
	}
	opts.ReadOnlyPaths.add(result, "")
	for _, r := range slices.Concat(result.Succeeded, result.Failed, result.Skipped) {
		if r.Action.Type != reposync.ActionDelete && r.Action.Repo.TargetPath != "" {
			opts.ListedPaths[accessPathKey(r.Action.Repo.TargetPath, "")] = true
		}
	}

	if opts.Depth >= opts.MaxDepth {
		fmt.Fprintf(opts.Out, "\n[recursive] Max depth %d reached, stopping.\n", opts.MaxDepth)
		return
	}

	var childDirs []string
	for _, r := range result.Succeeded {
		targetPath := r.Action.Repo.TargetPath
		if targetPath == "" {
			continue
		}

		absPath, err := filepath.Abs(targetPath)
		if err != nil {
			continue
		}

		if opts.Visited[absPath] {
			continue
		}

		configPath := filepath.Join(absPath, DefaultConfigFile)
		if _, err := os.Stat(configPath); err == nil && !slices.Contains(childDirs, absPath) {
			childDirs = append(childDirs, absPath)
		}
	}

	if len(childDirs) == 0 {
		return
	}

	fmt.Fprintf(opts.Out, "\n[recursive] Found %d child workspace(s) at depth %d:\n", len(childDirs), opts.Depth+1)
	for _, dir := range childDirs {
		fmt.Fprintf(opts.Out, "  → %s\n", dir)
	}

	// Every child counts before the first one syncs: a later sibling, or one
	// that does not load, may declare access to what an earlier one would reset.
	for _, dir := range childDirs {
		opts.addAccessConfigs(workspaceAccessConfigs(filepath.Join(dir, DefaultConfigFile), nil))
	}

	for _, dir := range childDirs {
		childOpts := opts
		childOpts.ReadOnly = opts.ReadOnlyPaths.has(dir, "")
		runChildSync(ctx, dir, childOpts)
	}
}

// runChildSync loads config, plans, and executes sync for a single child workspace.
// Errors are reported as warnings and do not propagate to the parent.
func runChildSync(ctx context.Context, childDir string, opts recursiveSyncOpts) {
	absPath, err := filepath.Abs(childDir)
	if err != nil {
		absPath = childDir
	}
	opts.Visited[absPath] = true

	configPath := filepath.Join(childDir, DefaultConfigFile)
	fmt.Fprintf(opts.Out, "\n[recursive] Syncing child workspace: %s (depth %d)\n", childDir, opts.Depth+1)

	// Load flat config
	loader := FileSpecLoader{}
	cfgData, err := loader.Load(ctx, configPath)
	if err != nil {
		fmt.Fprintf(opts.Out, "  ⚠️  Failed to load config: %v\n", err)
		return
	}

	strategyOverride, err := parseStrategyOverride(opts.Strategy)
	if err != nil {
		fmt.Fprintf(opts.Out, "  ⚠️  %v\n", err)
		return
	}
	if strategyOverride != "" {
		cfgData.overrideStrategy(strategyOverride)
	}

	configFile := filepath.Base(configPath)

	// Plan from flat config
	var allActions []reposync.Action
	if len(cfgData.Plan.Input.Repos) > 0 {
		flatActions := keepActionsOffEnclosingConfigDirs(createActionsFromFlatConfig(cfgData.Plan, childDir), opts.Enclosing, childDir, opts.Out)
		allActions = append(allActions, flatActions...)
	}

	// Load recursive/hierarchical config
	recursiveCfg, recursiveErr := config.LoadConfigRecursive(childDir, configFile)
	if recursiveErr != nil && !os.IsNotExist(recursiveErr) {
		fmt.Fprintf(opts.Out, "  ⚠️  Config warning: %v\n", recursiveErr)
	}

	if recursiveCfg != nil {
		if err := config.LoadWorkspaces(childDir, recursiveCfg, config.HybridMode); err == nil {
			// This is the post-execution recursion: child syncs always run for
			// real here, so the planners keep writing child configs.
			forgeActions, fErr := planForgeWorkspaces(ctx, recursiveCfg, opts.Enclosing, opts.Out, opts.Strategy, false, false)
			if fErr != nil {
				fmt.Fprintf(opts.Out, "  ⚠️  Failed to plan forge workspaces: %v\n", fErr)
			} else {
				allActions = append(allActions, keepActionsOffEnclosingConfigDirs(forgeActions, opts.Enclosing, childDir, opts.Out)...)
			}

			gitActions, gErr := planGitWorkspaces(ctx, recursiveCfg, childDir, opts.Enclosing, opts.Out, opts.Strategy, false)
			if gErr != nil {
				fmt.Fprintf(opts.Out, "  ⚠️  Failed to plan git workspaces: %v\n", gErr)
			} else {
				allActions = append(allActions, gitActions...)
			}
		}
	}

	// A config that plans nothing can still declare what later ones may write.
	if opts.AccessConfigs == nil {
		opts.AccessConfigs = &[]string{}
	}
	opts.addAccessConfigs(workspaceAccessConfigs(configPath, recursiveCfg))

	if len(allActions) == 0 {
		fmt.Fprintf(opts.Out, "  No repositories found in child workspace.\n")
		return
	}

	if opts.ReadOnly {
		allActions = limitToReadOnly(allActions, func(format string, args ...any) {
			fmt.Fprintf(opts.Out, "  ⚠️  "+format+"\n", args...)
		})
	}
	allActions, unknownAccess, accessWarnings := settleActions(allActions, childDir, *opts.AccessConfigs)
	for _, warning := range accessWarnings {
		fmt.Fprintf(opts.Out, "  ⚠️  %s\n", warning)
	}
	allActions = slices.DeleteFunc(allActions, func(action reposync.Action) bool {
		if action.Type != reposync.ActionDelete || !opts.ListedPaths.anyWithin(action.Repo.TargetPath, childDir) {
			return false
		}
		fmt.Fprintf(opts.Out, "  ⚠️  Keeping '%s': another config lists a repository there\n", action.Repo.TargetPath)
		return true
	})
	for i := range allActions {
		if opts.ReadOnlyPaths.has(allActions[i].Repo.TargetPath, childDir) {
			markActionsReadOnly(allActions[i : i+1])
		}
	}

	fmt.Fprintf(opts.Out, "  → %d repositories to sync\n", len(allActions))

	// Execute sync
	staticPlanner := &precomputedPlanner{actions: allActions}
	executor := reposync.GitExecutor{}
	state := reposync.NewInMemoryStateStore()
	orch := reposync.NewOrchestrator(staticPlanner, executor, state)

	runOpts := cfgData.Run
	if opts.Parallel > 0 {
		runOpts.Parallel = opts.Parallel
	}

	// Use consoleProgress (no ANSI in-place) for child syncs to avoid display conflicts
	progress := &consoleProgress{out: opts.Out}

	execResult, err := orch.Run(ctx, reposync.RunRequest{
		RunOptions: runOpts,
		Progress:   progress,
		State:      state,
	})
	if err != nil {
		fmt.Fprintf(opts.Out, "  ⚠️  Child workspace sync failed: %v\n", err)
		return
	}

	// push checks this record, because a repository outside this tree has no
	// config above it that names the read-only workspace.
	if err := recordReadOnlyWorkspaceAccess(ctx, execResult, childDir, unknownAccess); err != nil {
		fmt.Fprintf(opts.Out, "  ⚠️  Failed to record workspace access: %v\n", err)
	}

	succeeded := len(execResult.Succeeded)
	failed := len(execResult.Failed)
	fmt.Fprintf(opts.Out, "  [recursive] Done: %d succeeded, %d failed\n", succeeded, failed)

	// Continue recursion into deeper children
	childOpts := opts
	childOpts.Depth = opts.Depth + 1
	childOpts.Enclosing = append(slices.Clone(opts.Enclosing), absPath)
	syncChildWorkspaces(ctx, execResult, childOpts)
}

// scanForChildConfigs shows a dry-run preview of child workspaces that would be
// recursively synced. For existing repos it checks for .gz-git.yaml; for repos
// that will be cloned, it notes them as pending.
func scanForChildConfigs(out io.Writer, actions []reposync.Action, opts recursiveSyncOpts) {
	if opts.Depth+1 >= opts.MaxDepth {
		return
	}

	var existing []string
	var pending []string

	for _, action := range actions {
		targetPath := action.Repo.TargetPath
		if targetPath == "" {
			continue
		}

		absPath, err := filepath.Abs(targetPath)
		if err != nil {
			continue
		}

		if opts.Visited[absPath] {
			continue
		}

		// Check if target directory exists
		if _, err := os.Stat(targetPath); os.IsNotExist(err) {
			pending = append(pending, targetPath)
			continue
		}

		// Check for child config
		configPath := filepath.Join(absPath, DefaultConfigFile)
		if _, err := os.Stat(configPath); err == nil {
			existing = append(existing, absPath)
		}
	}

	if len(existing) == 0 && len(pending) == 0 {
		return
	}

	fmt.Fprintf(out, "\n[recursive] Child workspace scan (depth %d):\n", opts.Depth+1)
	for _, dir := range existing {
		fmt.Fprintf(out, "  → %s (has %s)\n", dir, DefaultConfigFile)
	}
	for _, dir := range pending {
		fmt.Fprintf(out, "  ? %s (will check after clone)\n", dir)
	}
}
