// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package repository

import (
	"context"
	"slices"
	"testing"

	"github.com/gizzahub/gzh-cli-gitforge/internal/gitcmd"
	"github.com/gizzahub/gzh-cli-gitforge/internal/testutil"
)

func TestBaseBranchMatcher(t *testing.T) {
	dir := testutil.TempGitRepoWithCommit(t)
	runGit(t, dir, "checkout", "-B", "main")
	runGit(t, dir, "remote", "add", "origin", "unused")
	runGit(t, dir, "remote", "add", "team/up", "unused")
	for _, ref := range []string{
		"refs/heads/topic/a", "refs/heads/both", "refs/tags/both", "refs/tags/v1",
		"refs/remotes/origin/topic/a", "refs/remotes/team/up/topic/a",
	} {
		runGit(t, dir, "update-ref", ref, "HEAD")
	}
	runGit(t, dir, "symbolic-ref", "refs/heads/alias", "refs/heads/topic/a")
	runGit(t, dir, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/topic/a")
	// What fetch --prune leaves behind when the default branch is deleted.
	runGit(t, dir, "symbolic-ref", "refs/remotes/team/up/HEAD", "refs/remotes/team/up/pruned")

	branches := []string{"main", "topic/a", "a", "both", "alias", "pruned", "v1", "HEAD"}
	tests := []struct {
		base string
		want []string
	}{
		{"topic/a", []string{"topic/a"}},
		{"heads/topic/a", []string{"topic/a"}},
		{"refs/heads/topic/a", []string{"topic/a"}},
		{"origin/topic/a", []string{"topic/a"}},
		{"refs/remotes/origin/topic/a", []string{"topic/a"}},
		{"origin", []string{"topic/a"}},
		{"team/up/topic/a", []string{"topic/a"}},
		{"alias", []string{"topic/a", "alias"}},
		{"TOPIC/A", []string{"topic/a"}},
		{"both", []string{"both"}},
		{"main", []string{"main"}},
		{"refs/tags/v1", nil},
		{"main~0", nil},
		{gitOut(t, dir, "rev-parse", "HEAD"), nil},
		// Already pruned: the spelling is all that is left.
		{"origin/pruned", []string{"pruned"}},
		{"refs/remotes/origin/pruned", []string{"pruned"}},
		{"team/up", []string{"pruned"}},
	}
	for _, tt := range tests {
		isBase := BaseBranchMatcher(context.Background(), gitcmd.NewExecutor(), dir, tt.base)
		var got []string
		for _, name := range branches {
			if isBase(name) {
				got = append(got, name)
			}
		}
		if !slices.Equal(got, tt.want) {
			t.Errorf("base %q matches %q, want %q", tt.base, got, tt.want)
		}
	}
}

// integFixture returns a clone on main and its remote. Both have integ, one
// commit ahead of main and holding all of the local branch topic.
func integFixture(t *testing.T) (dir, remote string) {
	t.Helper()
	remote = t.TempDir()
	runGit(t, remote, "init", "--bare")
	dir = testutil.TempGitRepoWithCommit(t)
	runGit(t, dir, "checkout", "-B", "main")
	runGit(t, dir, "remote", "add", "origin", remote)
	runGit(t, dir, "checkout", "-b", "integ")
	runGit(t, dir, "commit", "--allow-empty", "-m", "work")
	runGit(t, dir, "branch", "topic")
	runGit(t, dir, "checkout", "main")
	runGit(t, dir, "push", "-u", "origin", "main", "integ")
	return dir, remote
}

func TestBulkCleanup_KeepsItsBase(t *testing.T) {
	for _, base := range []string{"integ", "refs/heads/integ", "origin/integ", "refs/remotes/origin/integ"} {
		t.Run(base, func(t *testing.T) {
			dir, remote := integFixture(t)
			got := cleanupStale(t, BulkCleanupOptions{
				Directory: dir, IncludeGone: true, DeleteRemote: true, BaseBranch: base,
			})
			if !slices.Equal(got.DeletedBranches, []string{"topic"}) || len(got.FailedBranches) != 0 {
				t.Errorf("deleted %v, failed %+v, want only topic deleted", got.DeletedBranches, got.FailedBranches)
			}

			got = cleanupWith(t, BulkCleanupOptions{
				Directory: dir, IncludeMerged: true, DeleteRemote: true, BaseBranch: base,
			})
			if len(got.DeletedBranches) != 0 || len(got.FailedBranches) != 0 {
				t.Errorf("deleted %v, failed %+v, want nothing selected", got.DeletedBranches, got.FailedBranches)
			}
			if got.ProtectedCount != 2 {
				t.Errorf("protected = %d, want main and integ", got.ProtectedCount)
			}
			if !refExists(t, dir, "refs/heads/integ") || !refExists(t, remote, "refs/heads/integ") {
				t.Error("the base was deleted")
			}
		})
	}
}

// The prune takes away the ref that the base names, and with it leaves the local
// branch as the only one that holds the commits.
func TestBulkCleanup_KeepsBaseWhoseUpstreamIsGone(t *testing.T) {
	for _, base := range []string{"integ", "origin/integ", "origin"} {
		t.Run(base, func(t *testing.T) {
			dir, remote := integFixture(t)
			runGit(t, dir, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/integ")
			runGit(t, remote, "update-ref", "-d", "refs/heads/integ")

			// The second run starts with the ref already pruned.
			for range 2 {
				got := cleanupWith(t, BulkCleanupOptions{Directory: dir, IncludeGone: true, BaseBranch: base})
				if len(got.DeletedBranches) != 0 || got.ProtectedCount != 1 {
					t.Errorf("deleted %v, protected %d, want integ protected", got.DeletedBranches, got.ProtectedCount)
				}
			}
			if !refExists(t, dir, "refs/heads/integ") {
				t.Error("the base was deleted")
			}
		})
	}
}

// A tag of the same name must not hide the base, or main, from the name checks.
func TestBulkCleanup_KeepsStaleBaseWithTagOfSameName(t *testing.T) {
	dir, _ := integFixture(t)
	runGit(t, dir, "tag", "integ")
	got := cleanupStale(t, BulkCleanupOptions{Directory: dir, BaseBranch: "integ"})
	if !slices.Equal(got.DeletedBranches, []string{"topic"}) || len(got.FailedBranches) != 0 {
		t.Errorf("deleted %v, failed %+v, want only topic deleted", got.DeletedBranches, got.FailedBranches)
	}
}

func TestBulkCleanup_KeepsBuiltInNamesInAnyCase(t *testing.T) {
	dir := testutil.TempGitRepoWithCommit(t)
	runGit(t, dir, "checkout", "-B", "main")
	for _, name := range []string{"Develop", "Release/1", "Staging"} {
		runGit(t, dir, "branch", name)
	}
	// Patterns from the caller stay exact.
	got := cleanupStale(t, BulkCleanupOptions{Directory: dir, ProtectPatterns: []string{"staging"}})
	if !slices.Equal(got.DeletedBranches, []string{"Staging"}) {
		t.Errorf("deleted %v, want only Staging", got.DeletedBranches)
	}
}
