// Copyright (c) 2025 Gizzahub
// SPDX-License-Identifier: MIT

package repository

import (
	"context"
	"slices"
	"strings"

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

// BaseBranchMatcher returns a predicate for the names of the branch that base
// stands for, however base spells it: x, refs/heads/x, origin/x, origin. Cleanup
// keeps a branch of that name both locally and on every remote. A tag or a commit
// stands for no branch.
//
// The predicate ignores case. Where the filesystem does too, git accepts a base
// typed as X for the branch x; elsewhere this keeps one branch too many at worst.
func BaseBranchMatcher(ctx context.Context, executor *gitcmd.Executor, repoPath, base string) func(name string) bool {
	base = strings.TrimSpace(base)
	remotes, err := executor.RunLines(ctx, repoPath, "remote")
	if err != nil || !slices.Contains(remotes, DefaultRemoteName) {
		remotes = append(remotes, DefaultRemoteName)
	}

	var names []string
	add := func(ref string) {
		if name, ok := cutPrefixFold(ref, "refs/heads/"); ok {
			names = append(names, name)
		}
		// A remote name may contain a slash, so the first one does not end it.
		for _, remote := range remotes {
			if name, ok := cutPrefixFold(ref, "refs/remotes/"+remote+"/"); ok {
				names = append(names, name)
			}
		}
	}

	// git follows symbolic refs, so a branch that is one is kept as typed too.
	typed := strings.TrimPrefix(base, "refs/")
	add("refs/heads/" + strings.TrimPrefix(typed, "heads/"))

	// git gives no name for a base that is both a tag and a branch; the full
	// spellings still do.
	resolved := false
	for _, spelling := range []string{base, "refs/heads/" + base, "refs/remotes/" + base} {
		ref, err := executor.RunOutput(ctx, repoPath, "rev-parse", "--symbolic-full-name", spelling)
		if err == nil && ref != "" {
			add(ref)
			resolved = true
		}
	}
	if !resolved {
		// fetch --prune may just have dropped the remote-tracking ref, which
		// leaves the local branch as the last holder of its commits.
		typed = strings.TrimPrefix(typed, "remotes/")
		add("refs/remotes/" + typed)
		head := "refs/remotes/" + strings.TrimSuffix(typed, "/HEAD") + "/HEAD"
		if ref, err := executor.RunOutput(ctx, repoPath, "symbolic-ref", "--quiet", head); err == nil {
			add(ref)
		}
	}

	return func(name string) bool {
		return slices.ContainsFunc(names, func(n string) bool { return strings.EqualFold(n, name) })
	}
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
