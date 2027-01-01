// Copyright (c) 2025 Gizzahub
// SPDX-License-Identifier: MIT

package workspacecli

import (
	"context"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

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
	// Deferred is shared by the whole run: the deletions and the lifting of
	// read-only access that wait until every config was read.
	Deferred *deferredSync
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

// markPlanned notes that the directories of configs need no sync of their own,
// because the config above them planned them too.
func (opts recursiveSyncOpts) markPlanned(configs []string) {
	for _, path := range configs {
		if dir, err := filepath.Abs(filepath.Dir(path)); err == nil {
			opts.Visited[dir] = true
		}
	}
}

// enclosingOf lists the config directories that a config in dir must not sync:
// Enclosing and every directory above dir whose config this run has planned.
func (opts recursiveSyncOpts) enclosingOf(dir string) []string {
	enclosing := slices.Clone(opts.Enclosing)
	for _, visited := range slices.Sorted(maps.Keys(opts.Visited)) {
		if strings.HasPrefix(dir, visited+string(filepath.Separator)) && !slices.Contains(enclosing, visited) {
			enclosing = append(enclosing, visited)
		}
	}
	return enclosing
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
	if opts.Deferred == nil {
		opts.Deferred = newDeferredSync()
	}
	opts.ReadOnlyPaths.add(result, "")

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
		if _, err := os.Stat(configPath); !os.IsNotExist(err) && !slices.Contains(childDirs, absPath) {
			childDirs = append(childDirs, absPath)
		}
	}

	// Every child counts before the first one syncs: a later sibling, or one
	// that does not load or is too deep, may declare access to what an earlier
	// one would reset.
	for _, dir := range childDirs {
		opts.addAccessConfigs(workspaceAccessConfigs(filepath.Join(dir, DefaultConfigFile), nil))
	}

	if opts.Depth >= opts.MaxDepth {
		fmt.Fprintf(opts.Out, "\n[recursive] Max depth %d reached, stopping.\n", opts.MaxDepth)
		return
	}
	if len(childDirs) == 0 {
		return
	}

	fmt.Fprintf(opts.Out, "\n[recursive] Found %d child workspace(s) at depth %d:\n", len(childDirs), opts.Depth+1)
	for _, dir := range childDirs {
		fmt.Fprintf(opts.Out, "  → %s\n", dir)
	}

	for _, dir := range childDirs {
		// An earlier child may have planned this one as its config workspace.
		if opts.Visited[dir] {
			continue
		}
		childOpts := opts
		childOpts.Enclosing = opts.enclosingOf(dir)
		childOpts.ReadOnly = opts.ReadOnlyPaths.has(dir, "")
		runChildSync(ctx, dir, childOpts)
	}
}

// runChildSync loads config, plans, and executes sync for a single child workspace.
// Errors are reported as warnings and do not stop the other children. One that
// may hide a repository keeps the run from deleting orphans, and one that would
// fail a sync of the child on its own fails the whole run at its end.
func runChildSync(ctx context.Context, childDir string, opts recursiveSyncOpts) {
	absPath, err := filepath.Abs(childDir)
	if err != nil {
		absPath = childDir
	}
	opts.Visited[absPath] = true
	if opts.AccessConfigs == nil {
		opts.AccessConfigs = &[]string{}
	}
	if opts.Deferred == nil {
		opts.Deferred = newDeferredSync()
	}
	opts.Deferred.read[accessPathKey(absPath, "")] = true
	warnUnread := func(format string, args ...any) {
		message := fmt.Sprintf(format, args...)
		fmt.Fprintf(opts.Out, "  ⚠️  %s\n", message)
		opts.Deferred.miss("'%s': %s", absPath, message)
	}
	fail := func(format string, args ...any) {
		err := fmt.Errorf(format, args...)
		warnUnread("%v", err)
		opts.Deferred.failChild(absPath, err)
	}

	configPath := filepath.Join(childDir, DefaultConfigFile)
	fmt.Fprintf(opts.Out, "\n[recursive] Syncing child workspace: %s (depth %d)\n", childDir, opts.Depth+1)

	// Load flat config
	loader := FileSpecLoader{}
	cfgData, err := loader.Load(ctx, configPath)
	if err != nil {
		fail("Failed to load config: %w", err)
		return
	}

	strategyOverride, err := parseStrategyOverride(opts.Strategy)
	if err != nil {
		fail("%w", err)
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
	recursiveCfg, recursiveErr := loadSyncConfig(childDir, configFile)
	// A config that plans nothing can still declare what later ones may write.
	opts.addAccessConfigs(workspaceAccessConfigs(configPath, recursiveCfg))

	planned := false
	if recursiveCfg != nil {
		if err := config.LoadWorkspaces(childDir, recursiveCfg, config.HybridMode); err != nil {
			warnUnread("Failed to find workspaces: %v", err)
		} else {
			planned = true
			allActions = append(allActions, planChildWorkspaces(ctx, recursiveCfg, childDir, opts, fail)...)
			allActions = planChildConfigs(ctx, recursiveCfg, childDir, opts, allActions, recursiveErr, fail)
		}
	}
	if recursiveErr != nil && !planned {
		fail("Config warning: %w", recursiveErr)
	}

	if len(allActions) == 0 {
		fmt.Fprintf(opts.Out, "  No repositories found in child workspace.\n")
		return
	}

	if opts.ReadOnly {
		allActions = limitToReadOnly(allActions, func(format string, args ...any) {
			fmt.Fprintf(opts.Out, "  ⚠️  "+format+"\n", args...)
		})
	}
	settled, _, accessWarnings := settleActions(allActions, childDir, *opts.AccessConfigs)
	for _, warning := range accessWarnings {
		fmt.Fprintf(opts.Out, "  ⚠️  %s\n", warning)
	}
	for i := range settled {
		if opts.ReadOnlyPaths.has(settled[i].Repo.TargetPath, childDir) {
			markActionsReadOnly(settled[i : i+1])
		}
	}

	runOpts := cfgData.Run
	if opts.Parallel > 0 {
		runOpts.Parallel = opts.Parallel
	}
	allActions = opts.Deferred.hold(settled, allActions, childDir, runOpts.DryRun)

	fmt.Fprintf(opts.Out, "  → %d repositories to sync\n", len(allActions))
	if len(allActions) == 0 {
		return
	}

	// These repositories were unknown when the preview of the run was shown.
	for _, action := range allActions {
		if action.Type == reposync.ActionDelete {
			continue
		}
		if warning := discardedCommitsWarning(ctx, action); warning != "" {
			fmt.Fprintf(opts.Out, "  ⚠️  %s: %s\n", action.Repo.Name, warning)
		}
	}

	// Execute sync
	staticPlanner := &precomputedPlanner{actions: allActions}
	executor := reposync.GitExecutor{}
	state := reposync.NewInMemoryStateStore()
	orch := reposync.NewOrchestrator(staticPlanner, executor, state)

	// Use consoleProgress (no ANSI in-place) for child syncs to avoid display conflicts
	progress := &consoleProgress{out: opts.Out}

	execResult, err := orch.Run(ctx, reposync.RunRequest{
		RunOptions: runOpts,
		Progress:   progress,
		State:      state,
	})
	if err != nil {
		fail("Child workspace sync failed: %w", err)
		return
	}
	opts.Deferred.addSynced(execResult, childDir)
	opts.Deferred.failChild(absPath, errSyncPartialFailure(execResult))

	// push checks this record, because a repository outside this tree has no
	// config above it that names the read-only workspace. Only finish may lift
	// an earlier record, as a config read later can still declare it.
	if err := recordReadOnlyWorkspaceAccess(ctx, execResult, childDir, resultPaths(execResult, childDir)); err != nil {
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

// planChildWorkspaces plans the forge and git workspaces that cfg, the config
// in childDir, declares. What it cannot plan goes to fail.
func planChildWorkspaces(ctx context.Context, cfg *config.Config, childDir string, opts recursiveSyncOpts, fail func(format string, args ...any)) []reposync.Action {
	// This is the post-execution recursion: child syncs always run for real
	// here, so the planners keep writing child configs. A configLink inside a
	// synced repository never replaces a config that a user wrote.
	var actions []reposync.Action
	var kept []reposync.KeptDirectory
	forgeActions, err := planForgeWorkspacesLinking(ctx, cfg, opts.Enclosing, opts.Out, opts.Strategy, false, false, true, &kept)
	printKeptDirectories(opts.Out, kept)
	if err != nil {
		fail("Failed to plan forge workspaces: %w", err)
	} else {
		actions = append(actions, keepActionsOffEnclosingConfigDirs(forgeActions, opts.Enclosing, childDir, opts.Out)...)
	}

	gitActions, err := planGitWorkspacesLinking(ctx, cfg, childDir, opts.Enclosing, opts.Out, opts.Strategy, false, true)
	if err != nil {
		fail("Failed to plan git workspaces: %w", err)
	} else {
		actions = append(actions, gitActions...)
	}
	return actions
}

// planChildConfigs adds to childActions, the plan of cfg itself, what the config
// workspaces below cfg list at any depth, and returns both. Those that this run
// has read already are left out. loadErr is the error that came with cfg.
func planChildConfigs(ctx context.Context, cfg *config.Config, childDir string, opts recursiveSyncOpts, childActions []reposync.Action, loadErr error, fail func(format string, args ...any)) []reposync.Action {
	nodes, err := config.WalkConfigs(childDir, cfg)
	if err != nil {
		fail("Failed to plan config workspaces: %w", err)
		return childActions
	}
	known := make(map[*config.ConfigNode]bool)
	nodes = slices.DeleteFunc(nodes, func(node *config.ConfigNode) bool {
		known[node] = node.Parent != nil && (known[node.Parent] || opts.Deferred.read[accessPathKey(node.Dir, "")])
		return known[node]
	})

	var kept []reposync.KeptDirectory
	plan, err := configTreePlanner{
		out: opts.Out, strategyStr: opts.Strategy, kept: &kept, enclosing: opts.Enclosing, loadErr: loadErr,
	}.plan(ctx, nodes, childActions)
	printKeptDirectories(opts.Out, kept)
	if err != nil {
		fail("%w", err)
		return childActions
	}
	if plan.err != nil {
		fail("Config warning: %w", plan.err)
	}
	opts.Deferred.missing = append(opts.Deferred.missing, plan.missing...)
	opts.Deferred.addPlanned(childDir, plan.configs)
	opts.addAccessConfigs(plan.configs)
	opts.markPlanned(plan.configs)
	return plan.actions
}

// printKeptDirectories names the directories that orphan cleanup left in place.
func printKeptDirectories(out io.Writer, kept []reposync.KeptDirectory) {
	for _, dir := range kept {
		fmt.Fprintf(out, "⚠️  Keeping '%s': %s\n", dir.Path, dir.Reason)
	}
}

// scanForChildConfigs shows a dry-run preview of child workspaces that would be
// recursively synced. For existing repos it checks for .gz-git.yaml; for repos
// that will be cloned, it notes them as pending. Like the real run, it does not
// look inside skipped repositories.
func scanForChildConfigs(out io.Writer, actions []reposync.Action, opts recursiveSyncOpts) {
	if opts.Depth+1 >= opts.MaxDepth {
		return
	}

	var existing []string
	var pending []string

	for _, action := range actions {
		targetPath := action.Repo.TargetPath
		if targetPath == "" || action.Type == reposync.ActionSkip {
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
