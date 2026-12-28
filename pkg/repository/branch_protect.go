// Copyright (c) 2025 Gizzahub
// SPDX-License-Identifier: MIT

package repository

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"

	"github.com/gizzahub/gzh-cli-gitforge/internal/gitcmd"
)

// ProtectedBranches lists the branch names and patterns that require --force to
// delete. It is the single source of truth for protected-branch judgment: both
// the single-repo path (pkg/branch) and the bulk path (this package) resolve
// protection through IsProtected, so adding a pattern here closes it on every
// deletion path at once.
var ProtectedBranches = []string{
	"main",
	"master",
	"develop",
	"development",
	"release/*",
	"hotfix/*",
}

// IsProtected reports whether name matches a built-in protected branch pattern,
// in any case: a trunk is often named Main or Develop, and an answer of true only
// ever keeps a branch.
func IsProtected(name string) bool {
	name = strings.ToLower(name)
	for _, pattern := range ProtectedBranches {
		if matchBranchPattern(name, strings.ToLower(pattern)) {
			return true
		}
	}
	return false
}

// RequireBase returns an error when git cannot resolve base, as the caller gave it,
// to a commit. Without one, cleanup knows neither what is merged nor which branch
// to keep. Ask after fetch --prune, which can drop the ref that base names. A
// repository without any branch has nothing to lose, so there it is no error.
func RequireBase(ctx context.Context, executor *gitcmd.Executor, repoPath, base string) error {
	if _, err := executor.RunOutput(ctx, repoPath,
		"rev-parse", "--verify", "--quiet", "--end-of-options", strings.TrimSpace(base)+"^{commit}"); err == nil {
		return nil
	}
	refs, err := executor.RunLines(ctx, repoPath, "for-each-ref", "--count=1", "refs/heads/", "refs/remotes/")
	if err == nil && len(refs) == 0 {
		return nil
	}
	return fmt.Errorf("base %q does not resolve to a commit, so no merged, stale, gone or superseded branch was selected;"+
		" run again with a --base that exists in this repository", base)
}

// RequireUnmoved refuses the deletion of the local branch name when its tip is no
// longer sha, the one it was classified with. When mergedInto is not empty, that
// ref also has to contain sha still.
func RequireUnmoved(ctx context.Context, executor *gitcmd.Executor, repoPath, name, sha, mergedInto string) error {
	tip, err := executor.RunOutput(ctx, repoPath, "rev-parse", "--verify", "refs/heads/"+name)
	if err != nil || tip != sha {
		return fmt.Errorf("delete local %s: the branch moved since it was classified; run again to review it", name)
	}
	if mergedInto == "" {
		return nil
	}
	if _, err := executor.RunOutput(ctx, repoPath, "merge-base", "--is-ancestor", sha, mergedInto); err != nil {
		return fmt.Errorf("delete local %s: cannot confirm that %s still contains it; run again to review it", name, mergedInto)
	}
	return nil
}

// BaseBranchMatcher returns a predicate for the names of the branch that base
// stands for, however base spells it: x, refs/heads/x, origin/x, origin. Cleanup
// keeps a branch of that name both locally and on every remote. A tag or a commit
// stands for no branch.
//
// The predicate compares as nameMatcher does. Where the filesystem ignores case,
// git accepts a base typed as X for the branch x.
func BaseBranchMatcher(ctx context.Context, executor *gitcmd.Executor, repoPath, base string) func(name string) bool {
	base = strings.TrimSpace(base)
	remotes, _ := executor.RunLines(ctx, repoPath, "remote") //nolint:errcheck // without remotes only a base typed as a pruned ref goes unnoticed

	var names []string
	add := func(ref string) {
		if name, ok := cutPrefixFold(ref, "refs/heads/"); ok {
			names = append(names, name)
		}
		// A remote name may contain a slash, and the remote may be gone from the
		// config, so nothing tells where it ends. Keep every name it leaves.
		rest, ok := cutPrefixFold(ref, "refs/remotes/")
		for ok {
			if _, rest, ok = strings.Cut(rest, "/"); ok {
				names = append(names, rest)
			}
		}
	}

	// git follows symbolic refs, so a branch that is one is kept as typed too.
	typed := strings.TrimPrefix(base, "refs/")
	add("refs/heads/" + strings.TrimPrefix(typed, "heads/"))

	// So is x typed as origin/x, or as origin when that is its default branch.
	// Once the prune has dropped that ref, the same spelling can still resolve to
	// something else: a local branch origin/x or origin, or a commit when x looks
	// like git describe output.
	typed = strings.TrimPrefix(typed, "remotes/")
	for _, remote := range remotes {
		if _, ok := cutPrefixFold(typed, remote+"/"); ok {
			add("refs/remotes/" + typed)
		}
		if strings.EqualFold(strings.TrimSuffix(typed, "/HEAD"), remote) {
			if ref, err := executor.RunOutput(ctx, repoPath, "symbolic-ref", "--quiet", "refs/remotes/"+remote+"/HEAD"); err == nil {
				add(ref)
			}
		}
	}

	// git gives no name for a base that is both a tag and a branch; the full
	// spellings still do.
	for _, spelling := range []string{base, "refs/heads/" + base, "refs/remotes/" + base} {
		ref, err := executor.RunOutput(ctx, repoPath, "rev-parse", "--symbolic-full-name", spelling)
		if err == nil && ref != "" {
			add(ref)
		}
	}

	return nameMatcher(names)
}

// nameMatcher returns a predicate for the names that a filesystem can take for one
// of the given ones. Some ignore case and Unicode normalization, so that git finds
// the branch straße under the name STRASSE, and é in one code point or in two.
// Where the filesystem does not, this matches one branch too many at worst.
func nameMatcher(names []string) func(name string) bool {
	fold := func(name string) string {
		// The Unicode canonical caseless match. ToLower is for Cherokee, whose two
		// cases Fold only swaps. A Caser is not safe to share.
		return norm.NFD.String(cases.Fold().String(strings.ToLower(norm.NFD.String(name))))
	}
	folded := make(map[string]bool, len(names))
	for _, name := range names {
		folded[fold(name)] = true
	}
	return func(name string) bool { return folded[fold(name)] }
}

const (
	// InUseReason says why a branch that InUseMatcher matches is not deleted.
	InUseReason = "in use by a worktree (checked out, or being rebased or bisected)"

	// inUseUnknownReason says why no local branch is deleted when InUseMatcher fails.
	inUseUnknownReason = "cannot tell whether a worktree uses it"
)

// InUseRefusal adds InUseReason to the other reason for keeping a branch, if any.
func InUseRefusal(other string) string {
	return joinRefusals(InUseReason, other)
}

func joinRefusals(reason, other string) string {
	if other == "" {
		return reason
	}
	return reason + "; also " + other
}

// InUseMatcher returns a predicate for the names of the branches that this
// worktree or a linked one has checked out, or is rebasing or bisecting. git
// refuses to delete those, but on a filesystem that ignores case, checking out
// TOPIC puts HEAD on the branch topic and records it as TOPIC, which git does not
// recognize. So this compares as nameMatcher does.
func InUseMatcher(ctx context.Context, executor *gitcmd.Executor, repoPath string) (func(name string) bool, error) {
	gitDirs, err := worktreeGitDirs(ctx, executor, repoPath)
	if err != nil {
		return nil, fmt.Errorf("failed to find the worktrees: %w", err)
	}
	var names []string
	for _, gitDir := range gitDirs {
		head, err := headBranch(ctx, executor, repoPath, gitDir)
		if err != nil {
			return nil, fmt.Errorf("failed to read the branch of the worktree with the git directory %s: %w", gitDir, err)
		}
		recorded, err := operationBranches(gitDir)
		if err != nil {
			return nil, fmt.Errorf("failed to read the branches in use: %w", err)
		}
		names = append(append(names, head), recorded...)
	}
	return nameMatcher(names), nil
}

// worktreeGitDirs returns the git directory of every worktree of the repository.
func worktreeGitDirs(ctx context.Context, executor *gitcmd.Executor, repoPath string) ([]string, error) {
	// Not --path-format=absolute: before Git 2.31 it is echoed, without an error.
	common, err := executor.RunOutput(ctx, repoPath, "rev-parse", "--git-common-dir")
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(common) {
		common = filepath.Join(repoPath, common)
	}
	if common, err = filepath.Abs(common); err != nil {
		return nil, err
	}

	gitDirs := []string{common}
	entries, err := os.ReadDir(filepath.Join(common, "worktrees"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	for _, entry := range entries {
		gitDir := filepath.Join(common, "worktrees", entry.Name())
		// Without this file, git does not take the directory for a worktree.
		_, err := os.Stat(filepath.Join(gitDir, "gitdir"))
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			continue
		}
		gitDirs = append(gitDirs, gitDir)
	}
	return gitDirs, nil
}

// headBranch returns the branch that HEAD of the given git directory is on, or
// "" if it is detached. It asks git, because how HEAD is stored varies: it can be
// a file, a symbolic link or a reftable record. git worktree list does not do: it
// omits the branch of a main worktree that has core.bare set.
func headBranch(ctx context.Context, executor *gitcmd.Executor, repoPath, gitDir string) (string, error) {
	// Keep the original working directory for relative GIT_COMMON_DIR values.
	// GIT_DIR selects the worktree without passing path punctuation as arguments.
	// The work tree itself is not used and core.worktree may point to a missing path.
	env := []string{"GIT_DIR=" + gitDir}
	head, err := executor.RunOutputWithEnv(ctx, repoPath, env, "--work-tree=.", "symbolic-ref", "--quiet", "HEAD")
	if err == nil {
		name := strings.TrimPrefix(head, "refs/heads/")
		if name == "" {
			return "", fmt.Errorf("empty branch name in symbolic HEAD %q", head)
		}
		return name, nil
	}
	var gitErr *gitcmd.GitError
	if !errors.As(err, &gitErr) || gitErr.ExitCode != 1 {
		return "", err
	}
	// A missing reftable HEAD also looks detached. Verify the exact ref:
	// rev-parse can resolve a branch or tag named HEAD instead.
	if _, err := executor.RunOutputWithEnv(ctx, repoPath, env, "--work-tree=.", "show-ref", "--verify", "--head", "HEAD"); err != nil {
		return "", err
	}
	return "", nil
}

// operationBranches returns the branches that a rebase or bisect in the worktree
// with the given git directory will come back to. git only has files for these.
// The result can include commit IDs, which the files hold besides branches.
func operationBranches(gitDir string) ([]string, error) {
	var names []string
	for _, file := range []string{
		"rebase-merge/head-name", "rebase-merge/update-refs", "rebase-apply/head-name", "BISECT_START",
	} {
		data, err := os.ReadFile(filepath.Join(gitDir, file)) // #nosec G304 -- a fixed name in the git directory.
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for line := range strings.Lines(string(data)) {
			names = append(names, strings.TrimPrefix(strings.TrimSpace(line), "refs/heads/"))
		}
	}
	return names, nil
}

// cutPrefixFold is strings.CutPrefix for an ASCII prefix in any case.
func cutPrefixFold(s, prefix string) (string, bool) {
	if len(s) < len(prefix) || !strings.EqualFold(s[:len(prefix)], prefix) {
		return s, false
	}
	return s[len(prefix):], true
}

// matchBranchPattern checks if name matches pattern (supports a trailing *
// wildcard, e.g. "release/*"). It is exact: caller-supplied patterns use it too.
func matchBranchPattern(name, pattern string) bool {
	if pattern == name {
		return true
	}
	if pattern != "" && pattern[len(pattern)-1] == '*' {
		prefix := pattern[:len(pattern)-1]
		return len(name) >= len(prefix) && name[:len(prefix)] == prefix
	}
	return false
}

// RetirableTrunkNames lists the built-in protected names that a canonical-branch
// declaration is allowed to overrule.
//
// It is deliberately narrower than ProtectedBranches, and deliberately a list of
// its own rather than "ProtectedBranches minus a couple of patterns": the two
// lists answer different questions, and deriving one from the other would widen
// this one silently the next time a pattern is added above.
//
// release/* and hotfix/* are absent on purpose. They are protected for a
// different reason than the trunk names are — a release line is *expected* to be
// an ancestor of the trunk, which is exactly the shape the non-canonical gate
// looks for, so every merged release branch would qualify. Retiring those is a
// release-policy decision, not a duplicate-trunk cleanup.
var RetirableTrunkNames = []string{
	"main",
	"master",
	"develop",
	"development",
}

// IsRetirableTrunkName reports whether a declared canonical branch may overrule
// built-in protection for this name. Unlike IsProtected it is exact, because true
// permits a deletion.
//
// name must be the bare branch name, as normalizeCleanupBranch produces. A
// remote-tracking spelling ("remotes/origin/master", "origin/master") matches
// nothing here and is therefore not retirable — the safe answer, and one callers
// may rely on: it is what stops a hand-assembled CleanupReport carrying a
// qualified name from reaching a delete.
func IsRetirableTrunkName(name string) bool {
	for _, candidate := range RetirableTrunkNames {
		if name == candidate {
			return true
		}
	}
	return false
}
