// Copyright (c) 2027 Gizzahub
// SPDX-License-Identifier: MIT

package workspacecli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/gizzahub/gzh-cli-gitforge/internal/gitcmd"
	"github.com/gizzahub/gzh-cli-gitforge/pkg/reposync"
)

const originHeadRef = "refs/remotes/origin/HEAD"

// discardedCommitsWarning describes the local commits that an update would
// discard, or returns "" when there are none. Only reset and reclone discard
// commits. A repository that cannot be checked gets a warning too, because
// silence would read as "checked and safe".
//
// Nothing is fetched before this check, so the count is against the last fetched refs.
func discardedCommitsWarning(ctx context.Context, action reposync.Action) string {
	// ParseStrategy also maps the former name of reclone. The executor refuses
	// an unknown strategy, so nothing is lost there.
	strategy, err := reposync.ParseStrategy(string(action.Strategy))
	if err != nil || (strategy != reposync.StrategyReset && strategy != reposync.StrategyReclone) {
		return ""
	}

	// Without this check git would search the parent directories and count the
	// commits of an enclosing repository.
	path := action.Repo.TargetPath
	if _, statErr := os.Stat(filepath.Join(path, ".git")); errors.Is(statErr, os.ErrNotExist) {
		return ""
	}

	count, base := 0, "any origin branch"
	if strategy == reposync.StrategyReclone {
		count, err = countRecloneDiscards(ctx, path)
	} else {
		count, base, err = countResetDiscards(ctx, path, action.Repo.Branch)
	}

	switch {
	case err != nil:
		return fmt.Sprintf("could not be checked for local commits that %s would discard: %v", strategy, err)
	case count == 0:
		return ""
	case count == 1:
		return fmt.Sprintf("1 local commit not on %s will be discarded by %s", base, strategy)
	default:
		return fmt.Sprintf("%d local commits not on %s will be discarded by %s", count, base, strategy)
	}
}

// countResetDiscards counts the commits that a reset drops from the branch it
// resets, and names the remote branch it resets to. Like the executor, it takes
// the first configured branch that exists on origin, which need not be the one
// checked out now, and uses origin/HEAD when no branch is configured.
func countResetDiscards(ctx context.Context, path, configured string) (count int, base string, err error) {
	named := false
	for candidate := range strings.SplitSeq(configured, ",") {
		branch := strings.TrimSpace(candidate)
		if branch == "" {
			continue
		}
		if branch == "HEAD" {
			named = false
			break
		}
		named = true
		if err := gitcmd.SanitizeBranchName(branch); err != nil {
			return 0, "", fmt.Errorf("invalid configured branch name %q: %w", branch, err)
		}

		remoteRef, localRef := "refs/remotes/origin/"+branch, "refs/heads/"+branch
		onRemote, err := refExists(ctx, path, remoteRef)
		if err != nil {
			return 0, "", err
		}
		onLocal, err := refExists(ctx, path, localRef)
		if err != nil {
			return 0, "", err
		}
		base = "origin/" + branch
		switch {
		case onRemote && onLocal:
			count, err = countCommits(ctx, path, remoteRef+".."+localRef)
			return count, base, err
		case onRemote:
			// The executor creates the branch from origin.
			return 0, base, nil
		case onLocal:
			// Only a fetch can tell whether the executor will pick this branch.
			return 0, "", fmt.Errorf("%s has not been fetched", base)
		}
	}
	if named {
		return 0, "", fmt.Errorf("no configured branch has been fetched: %s", configured)
	}

	exists, err := refExists(ctx, path, originHeadRef)
	if err != nil {
		return 0, "", err
	}
	if !exists {
		return 0, "", errors.New("origin/HEAD is not set")
	}
	count, err = countCommits(ctx, path, originHeadRef+"..HEAD")
	return count, "origin/HEAD", err
}

// countRecloneDiscards counts the commits of every local branch, because
// reclone deletes the whole repository and not only the current branch.
func countRecloneDiscards(ctx context.Context, path string) (int, error) {
	refs, err := gitQuery(ctx, path, "for-each-ref", "--count=1", "refs/remotes/origin")
	if err != nil {
		return 0, err
	}
	if refs == "" {
		return 0, errors.New("no origin branch has been fetched")
	}
	return countCommits(ctx, path, "HEAD", "--branches", "--not", "--remotes=origin")
}

func countCommits(ctx context.Context, path string, revisions ...string) (int, error) {
	output, err := gitQuery(ctx, path, append([]string{"rev-list", "--count"}, revisions...)...)
	if err != nil {
		return 0, err
	}
	count, err := strconv.Atoi(output)
	if err != nil {
		return 0, fmt.Errorf("parse commit count: %w", err)
	}
	return count, nil
}

// refExists reports whether the exact ref exists. git show-ref exits with 1
// when it does not; any other failure is an error.
func refExists(ctx context.Context, path, ref string) (bool, error) {
	_, err := gitQuery(ctx, path, "show-ref", "--verify", "--quiet", ref)
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		return false, nil
	}
	return err == nil, err
}

func gitQuery(ctx context.Context, path string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", path}, args...)...) // #nosec G204 -- read-only queries; branch names are sanitized and no shell is used.
	output, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && len(exitErr.Stderr) > 0 {
			return "", fmt.Errorf("git %s: %w (%s)", args[0], err, strings.TrimSpace(string(exitErr.Stderr)))
		}
		return "", fmt.Errorf("git %s: %w", args[0], err)
	}
	return strings.TrimSpace(string(output)), nil
}
