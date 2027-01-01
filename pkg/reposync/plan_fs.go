// Copyright (c) 2025 Gizzahub
// SPDX-License-Identifier: MIT

package reposync

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// FSPlanner inspects the filesystem to decide clone/update/delete actions.
type FSPlanner struct{}

var errEmptyRepos = errors.New("no repositories provided")

// Plan implements Planner by checking target paths and optional orphan cleanup.
func (FSPlanner) Plan(ctx context.Context, req PlanRequest) (Plan, error) {
	if len(req.Input.Repos) == 0 {
		return Plan{}, errEmptyRepos
	}

	defaultStrategy := req.Options.DefaultStrategy
	if defaultStrategy == "" {
		defaultStrategy = DefaultStrategy
	}

	actions := make([]Action, 0, len(req.Input.Repos))

	for _, repo := range req.Input.Repos {
		select {
		case <-ctx.Done():
			return Plan{}, ctx.Err()
		default:
		}

		repo.Strategy = effectiveStrategy(repo.Strategy, defaultStrategy)
		repo.TargetPath = filepath.Clean(repo.TargetPath)

		action := planForRepo(repo)
		actions = append(actions, action)
	}

	plan := Plan{Actions: actions}
	if req.Options.CleanupOrphans && len(req.Options.Roots) > 0 {
		orphans, err := findOrphans(ctx, req.Options.Roots, req.Input.Repos)
		if err != nil {
			return Plan{}, err
		}
		plan.addAll(orphans)
	}

	return plan, nil
}

func planForRepo(repo RepoSpec) Action {
	info, err := os.Stat(repo.TargetPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return Action{
				Repo:      repo,
				Type:      ActionClone,
				Strategy:  repo.Strategy,
				Reason:    "target missing",
				PlannedBy: "fs",
			}
		}
		return Action{
			Repo:      repo,
			Type:      ActionClone,
			Strategy:  repo.Strategy,
			Reason:    fmt.Sprintf("stat error: %v", err),
			PlannedBy: "fs",
		}
	}

	if !info.IsDir() {
		return Action{
			Repo:      repo,
			Type:      ActionClone,
			Strategy:  repo.Strategy,
			Reason:    "target exists but is not a directory",
			PlannedBy: "fs",
		}
	}

	if isGitRepo(repo.TargetPath) {
		return Action{
			Repo:      repo,
			Type:      ActionUpdate,
			Strategy:  repo.Strategy,
			Reason:    "git repository detected",
			PlannedBy: "fs",
		}
	}

	// Non-git directory: plan a clone. The executor refuses a non-empty
	// directory unless the clone strategy was declared for the repository.
	return Action{
		Repo:      repo,
		Type:      ActionClone,
		Strategy:  repo.Strategy,
		Reason:    "directory exists without a git repository",
		PlannedBy: "fs",
	}
}

// addOrphan plans the deletion of an unexpected directory if it is a git
// repository. Anything else may be the user's own folder, so it is only reported.
func (p *Plan) addOrphan(path, reason, plannedBy string) {
	_, isRepo, err := inspectTarget(path)
	if err != nil {
		p.Kept = append(p.Kept, KeptDirectory{
			Path:   path,
			Reason: fmt.Sprintf("cannot tell whether it is a git repository: %v", err),
		})
		return
	}
	if !isRepo {
		p.Kept = append(p.Kept, KeptDirectory{Path: path, Reason: "not a git repository"})
		return
	}
	p.Actions = append(p.Actions, Action{
		Repo:      RepoSpec{Name: filepath.Base(path), TargetPath: path},
		Type:      ActionDelete,
		Reason:    reason,
		PlannedBy: plannedBy,
	})
}

// addAll appends the actions and the kept directories of other.
func (p *Plan) addAll(other Plan) {
	p.Actions = append(p.Actions, other.Actions...)
	p.Kept = append(p.Kept, other.Kept...)
}

// findOrphans plans the deletion of the git repositories directly below the roots
// that neither are nor lead to an expected repository, and reports the other
// unexpected directories as kept. Directories are compared by identity, because a
// root and a target path can spell the same one differently.
//
// Every path is checked before a root is listed, and a path that leaves open which
// directory is meant fails the whole cleanup. Roots are listed as they were given,
// because rewriting one could open a directory nobody asked to clean up.
func findOrphans(ctx context.Context, roots []string, repos []RepoSpec) (Plan, error) {
	for _, root := range roots {
		if err := checkCleanupPath(root); err != nil {
			return Plan{}, fmt.Errorf("orphan cleanup root: %w", err)
		}
	}
	keepDirs, err := repoDirs(repos)
	if err != nil {
		return Plan{}, err
	}

	var orphans Plan
	for _, root := range roots {
		if err := ctx.Err(); err != nil {
			return Plan{}, err
		}

		entries, err := os.ReadDir(root)
		if err != nil {
			continue // Nothing to clean up in a root that cannot be read
		}

		for _, entry := range entries {
			name := entry.Name()
			if !entry.IsDir() || strings.HasPrefix(name, ".") {
				continue
			}
			path := filepath.Join(root, name)
			keep, err := isAnyOf(path, keepDirs)
			if err != nil {
				return Plan{}, err
			}
			if !keep {
				orphans.addOrphan(path, "orphan repository", "fs")
			}
		}
	}

	return orphans, nil
}

// checkCleanupPath rejects a path that does not say which directory is meant. An
// empty path names none. A leading "~" or "~user" was meant for the shell to
// expand, but the file system takes it for a directory of that name, so the real
// repositories would look like orphans. Such a directory can be given as "./~name".
//
// Planning cleans paths, which drops "link/.." although the system goes to the
// parent of the link target. Each ".." must therefore lead to the same directory
// before and after cleaning. If it leads nowhere before, only the cleaned path
// names a directory, and there is nothing to confuse it with.
func checkCleanupPath(path string) error {
	if path == "" {
		return errors.New("empty path")
	}
	if strings.HasPrefix(path, "~") {
		return fmt.Errorf("path %q: expand ~ before planning", path)
	}

	for end := 1; end <= len(path); end++ {
		atElementEnd := end == len(path) || os.IsPathSeparator(path[end])
		if !atElementEnd || !strings.HasSuffix(path[:end], "..") {
			continue
		}
		given, err := os.Stat(path[:end])
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("path %q: %w", path, err)
		}
		cleaned, err := os.Stat(filepath.Clean(path[:end]))
		if err != nil {
			return fmt.Errorf("path %q: %w", path, err)
		}
		if !os.SameFile(given, cleaned) {
			return fmt.Errorf("path %q: names another directory than %q", path, filepath.Clean(path))
		}
	}
	return nil
}

// repoDirs returns every existing directory on the way to the target path of a
// repository, including the directories that symbolic links pass through.
func repoDirs(repos []RepoSpec) ([]os.FileInfo, error) {
	dirs := make(map[string]os.FileInfo) // by physical path
	for _, repo := range repos {
		if err := checkCleanupPath(repo.TargetPath); err != nil {
			return nil, fmt.Errorf("target of repository %q before orphan cleanup: %w", repo.Name, err)
		}
		target, err := walkablePath(repo.TargetPath)
		if err == nil {
			err = collectDirs(dirs, target)
		}
		if err != nil {
			return nil, fmt.Errorf("resolve target path %q before orphan cleanup: %w", repo.TargetPath, err)
		}
	}
	return slices.Collect(maps.Values(dirs)), nil
}

func isGitRepo(path string) bool {
	gitPath := filepath.Join(path, ".git")
	if _, err := os.Stat(gitPath); err == nil {
		return true
	}
	return false
}

func effectiveStrategy(repo, fallback Strategy) Strategy {
	if repo != "" {
		return repo
	}
	return fallback
}
