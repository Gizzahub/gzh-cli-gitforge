// Copyright (c) 2027 Gizzahub
// SPDX-License-Identifier: MIT

package workspacecli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/gizzahub/gzh-cli-gitforge/pkg/config"
	"github.com/gizzahub/gzh-cli-gitforge/pkg/reposync"
)

// deferredSync collects what a recursive sync can decide only after its last
// config was read. An orphan of one config may be a repository of another that
// is not cloned, or not even known, yet; and a repository synced as writable
// may be declared read-only further down. So nothing is deleted, and no
// recorded read-only access is lifted, before finish.
//
// All paths in it are absolute.
type deferredSync struct {
	planned     []reposync.Action        // every repository, and every deletion held back
	rootDeletes repoPaths                // the deletions the root config planned
	synced      reposync.ExecutionResult // what ran so far
	read        repoPaths                // directories whose config the run read
	unread      []string                 // why the run does not know every repository
	childErrs   []error                  // what failed below the root config
	unsynced    []string                 // directories of config workspaces below it, which are not planned
}

func newDeferredSync() *deferredSync {
	return &deferredSync{rootDeletes: make(repoPaths), read: make(repoPaths)}
}

// miss notes that some repositories stay unknown to this run.
func (d *deferredSync) miss(format string, args ...any) {
	if reason := fmt.Sprintf(format, args...); !slices.Contains(d.unread, reason) {
		d.unread = append(d.unread, reason)
	}
}

// failChild notes err, if any, as a failure of the config in dir. Unlike miss,
// it fails the run: a repository can also stay unknown without an error, such as
// below the depth limit.
func (d *deferredSync) failChild(dir string, err error) {
	if err != nil {
		d.childErrs = append(d.childErrs, fmt.Errorf("child workspace '%s': %w", dir, err))
	}
}

// hold registers settled actions and returns the ones to run now: all but the
// deletions. raw holds the same actions before they were settled. A deletion is
// kept as every workspace planned it, because settling merges read-only and
// writable owners, and finish has to ask for each of them.
//
// A dry run deletes nothing, so its deletions stay with the other actions.
func (d *deferredSync) hold(settled, raw []reposync.Action, baseDir string, dryRun bool) []reposync.Action {
	run := make([]reposync.Action, 0, len(settled))
	held := make(repoPaths)
	for _, action := range settled {
		if action.Type != reposync.ActionDelete {
			d.planned = append(d.planned, withAbsolutePath(action, baseDir))
			run = append(run, action)
			continue
		}
		if dryRun {
			run = append(run, action)
		} else if action.Repo.TargetPath != "" {
			held[accessPathKey(action.Repo.TargetPath, baseDir)] = true
		}
	}
	for _, action := range raw {
		if action.Type == reposync.ActionDelete && action.Repo.TargetPath != "" && held.has(action.Repo.TargetPath, baseDir) {
			d.planned = append(d.planned, withAbsolutePath(action, baseDir))
		}
	}
	return run
}

// addRoot registers the configs that the root planned at once: its own, whose
// loading ended with loadErr, and those of its config workspaces. It returns
// accessConfigs with the configs that those in turn name, which were not read.
func (d *deferredSync) addRoot(configDir string, accessConfigs []string, loadErr error) []string {
	d.read[accessPathKey(configDir, "")] = true
	if loadErr != nil {
		d.miss("'%s': %v", configDir, loadErr)
	}
	all := slices.Clone(accessConfigs)
	for _, configPath := range accessConfigs[1:] {
		dir := filepath.Dir(configPath)
		d.read[accessPathKey(dir, "")] = true

		// The plan only warns about a part that does not load, and it leaves
		// out the config workspaces of a config workspace.
		cfg, err := config.LoadConfigRecursive(dir, filepath.Base(configPath))
		if err == nil {
			err = config.LoadWorkspaces(dir, cfg, config.HybridMode)
		}
		if err != nil {
			d.miss("'%s': %v", dir, err)
			continue
		}
		for _, nested := range workspaceAccessConfigs(configPath, cfg)[1:] {
			if !slices.Contains(all, nested) {
				all = append(all, nested)
			}
		}
	}
	return all
}

// holdRoot is hold for the root config, whose deletions finish reports back.
func (d *deferredSync) holdRoot(settled, raw []reposync.Action, configDir string, dryRun bool) []reposync.Action {
	run := d.hold(settled, raw, configDir, dryRun)
	for _, action := range d.planned {
		if action.Type == reposync.ActionDelete {
			d.rootDeletes[accessPathKey(action.Repo.TargetPath, "")] = true
		}
	}
	return run
}

// addSynced registers the result of one config.
func (d *deferredSync) addSynced(result reposync.ExecutionResult, baseDir string) {
	add := func(to *[]reposync.ActionResult, results []reposync.ActionResult) {
		for _, r := range results {
			r.Action = withAbsolutePath(r.Action, baseDir)
			*to = append(*to, r)
		}
	}
	add(&d.synced.Succeeded, result.Succeeded)
	add(&d.synced.Failed, result.Failed)
	add(&d.synced.Skipped, result.Skipped)
}

// finish records the access of every synced repository and runs the deletions
// that nothing forbids, both judged by accessConfigs, the configs of the whole
// run. When the run does not know every repository, it deletes nothing and
// lifts no recorded access. It returns the results of the root's deletions, and
// adds the failed ones of the other configs to childErrs.
func (d *deferredSync) finish(ctx context.Context, out io.Writer, accessConfigs []string, opts reposync.RunOptions) (reposync.ExecutionResult, error) {
	d.findUnread(ctx, accessConfigs)
	accessErr := d.recordAccess(ctx, accessConfigs)
	if accessErr != nil {
		accessErr = fmt.Errorf("record workspace access: %w", accessErr)
	}
	deleted, deleteErr := d.deleteOrphans(ctx, out, accessConfigs, opts)
	return deleted, errors.Join(accessErr, deleteErr)
}

// findUnread notes every repository that is missing or may hold an outdated
// config, and every config that the run found but did not sync.
func (d *deferredSync) findUnread(ctx context.Context, accessConfigs []string) {
	if err := ctx.Err(); err != nil {
		d.miss("the sync was interrupted: %v", err)
	}
	for _, r := range d.synced.Failed {
		if r.Action.Type != reposync.ActionDelete {
			d.miss("'%s' failed to sync", r.Action.Repo.TargetPath)
		}
	}
	for _, r := range d.synced.Succeeded {
		if r.Action.Type != reposync.ActionDelete && mayBeOutdated(ctx, r) {
			d.miss("'%s' was not brought up to date", r.Action.Repo.TargetPath)
		}
	}
	for _, r := range d.synced.Skipped {
		if r.Action.Strategy == reposync.StrategySkip {
			d.miss("'%s' was left as it is by the skip strategy", r.Action.Repo.TargetPath)
		}
	}
	reported := resultPaths(d.synced, "")
	for _, action := range d.planned {
		path := action.Repo.TargetPath
		if action.Type == reposync.ActionDelete || path == "" {
			continue
		}
		if _, err := os.Stat(path); err != nil {
			d.miss("'%s' is not there", path)
			continue
		}
		if !reported.has(path, "") {
			d.miss("'%s' was not synced", path)
		}
		if _, err := os.Lstat(filepath.Join(path, DefaultConfigFile)); !os.IsNotExist(err) && !d.read.has(path, "") {
			d.miss("the config in '%s' was not synced", path)
		}
	}
	for _, configPath := range accessConfigs {
		if dir := filepath.Dir(configPath); !d.read.has(dir, "") {
			d.miss("the config in '%s' was not synced", dir)
		}
	}
}

// mayBeOutdated reports whether a repository that synced without an error can
// still hold an older config than its remote. None of these is an error: an
// update skipped for a dirty tree, which has no PostStatus, a conflicting rebase
// that was aborted, and a fetch, which leaves the working tree as it was.
func mayBeOutdated(ctx context.Context, r reposync.ActionResult) bool {
	status := r.PostStatus
	if status == nil || status.StatusErr != nil || status.BehindBy > 0 || status.HasConflicts {
		return true
	}
	switch r.Action.Strategy {
	case reposync.StrategyPull:
		return status.IsDirty
	case reposync.StrategyRebase, reposync.StrategyFetch:
		return status.IsDirty || !containsRemoteTarget(ctx, r.Action.Repo, status.Branch)
	case reposync.StrategyReset, reposync.StrategyReclone, reposync.StrategySkip:
		// Reset and reclone replace the working tree with the remote state, and
		// a skip that succeeded was a fresh clone.
	}
	return false
}

// containsRemoteTarget reports whether HEAD contains the remote branch that the
// repository syncs to. That need not be the upstream of the current branch,
// which BehindBy counts from. The executor checks out the configured branch it
// resolved, and falls back to origin/HEAD.
func containsRemoteTarget(ctx context.Context, repo reposync.RepoSpec, current string) bool {
	target := "refs/remotes/origin/HEAD"
	for candidate := range strings.SplitSeq(repo.Branch, ",") {
		candidate = strings.TrimSpace(candidate)
		if candidate == "HEAD" {
			break
		}
		if candidate != "" && candidate == current {
			target = "refs/remotes/origin/" + candidate
			break
		}
	}
	// A target that cannot be read fails too, and so counts as not contained.
	return exec.CommandContext(ctx, "git", "-C", repo.TargetPath, "merge-base", "--is-ancestor", target, "HEAD").Run() == nil // #nosec G204 -- fixed git query for a selected repository.
}

func (d *deferredSync) recordAccess(ctx context.Context, accessConfigs []string) error {
	unknown := make(repoPaths)
	for _, results := range [][]reposync.ActionResult{d.synced.Succeeded, d.synced.Failed, d.synced.Skipped} {
		for i := range results {
			action := &results[i].Action
			if action.Type == reposync.ActionDelete || action.Repo.TargetPath == "" {
				continue
			}
			readOnly, err := config.WorkspaceDeclaredReadOnly(action.Repo.TargetPath, accessConfigs...)
			if readOnly {
				action.ReadOnly = true
			} else if err != nil || len(d.unread) > 0 {
				unknown[accessPathKey(action.Repo.TargetPath, "")] = true
			}
		}
	}
	return recordReadOnlyWorkspaceAccess(ctx, d.synced, "", unknown)
}

func (d *deferredSync) deleteOrphans(ctx context.Context, out io.Writer, accessConfigs []string, opts reposync.RunOptions) (reposync.ExecutionResult, error) {
	isDelete := func(action reposync.Action) bool { return action.Type == reposync.ActionDelete }
	if !slices.ContainsFunc(d.planned, isDelete) {
		return reposync.ExecutionResult{}, nil
	}
	fmt.Fprintln(out, "\n[recursive] Removing orphans:")
	if len(d.unread) > 0 {
		fmt.Fprintln(out, "  ⚠️  Not every repository is known, so nothing is removed:")
		for _, reason := range d.unread {
			fmt.Fprintf(out, "     - %s\n", reason)
		}
		for _, action := range deduplicateActions(d.planned, "") {
			if isDelete(action) {
				fmt.Fprintf(out, "  ⚠️  Keeping '%s'\n", action.Repo.TargetPath)
			}
		}
		return reposync.ExecutionResult{}, nil
	}

	allowed := deduplicateActions(dropForbiddenDeletes(d.planned, "", accessConfigs, func(format string, args ...any) {
		fmt.Fprintf(out, "  ⚠️  "+format+"\n", args...)
	}), "")
	allowed = slices.DeleteFunc(allowed, func(action reposync.Action) bool { return !isDelete(action) })
	if len(allowed) == 0 {
		return reposync.ExecutionResult{}, nil
	}

	// These were never part of a resumable run, and dry runs hold nothing back.
	opts.Resume = false
	opts.DryRun = false
	state := reposync.NewInMemoryStateStore()
	result, err := reposync.NewOrchestrator(&precomputedPlanner{actions: allowed}, reposync.GitExecutor{}, state).Run(ctx, reposync.RunRequest{
		RunOptions: opts,
		Progress:   &consoleProgress{out: out},
		State:      state,
	})
	if err != nil {
		return reposync.ExecutionResult{}, fmt.Errorf("remove orphans: %w", err)
	}
	notRoot := func(r reposync.ActionResult) bool { return !d.rootDeletes.has(r.Action.Repo.TargetPath, "") }
	for _, r := range result.Failed {
		if notRoot(r) {
			d.childErrs = append(d.childErrs, fmt.Errorf("remove orphan '%s' of a child workspace: %w", r.Action.Repo.TargetPath, r.Error))
		}
	}
	result.Succeeded = slices.DeleteFunc(result.Succeeded, notRoot)
	result.Failed = slices.DeleteFunc(result.Failed, notRoot)
	result.Skipped = slices.DeleteFunc(result.Skipped, notRoot)
	return result, nil
}

// resultPaths returns every repository in result.
func resultPaths(result reposync.ExecutionResult, baseDir string) repoPaths {
	paths := make(repoPaths)
	for _, r := range slices.Concat(result.Succeeded, result.Failed, result.Skipped) {
		if r.Action.Repo.TargetPath != "" {
			paths[accessPathKey(r.Action.Repo.TargetPath, baseDir)] = true
		}
	}
	return paths
}

func withAbsolutePath(action reposync.Action, baseDir string) reposync.Action {
	if action.Repo.TargetPath != "" {
		path := absoluteFrom(action.Repo.TargetPath, baseDir)
		if abs, err := filepath.Abs(path); err == nil {
			path = abs
		}
		action.Repo.TargetPath = path
	}
	return action
}
