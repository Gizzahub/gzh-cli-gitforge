// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package repository

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/gizzahub/gzh-cli-gitforge/internal/testutil"
)

func cleanupStale(t *testing.T, opts BulkCleanupOptions) RepositoryCleanupResult {
	t.Helper()
	// Any commit is older than a nanosecond, so every branch but main is stale
	// and is deleted with -D, which does not look at unmerged commits.
	opts.IncludeStale, opts.StaleThreshold = true, 1
	result, err := NewClient().BulkCleanup(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Repositories) != 1 {
		t.Fatalf("processed %d repositories, want 1", len(result.Repositories))
	}
	return result.Repositories[0]
}

// The run classifies branches again after the operator said yes. What it
// deletes has to be what was shown, not what is eligible by then.
func TestBulkCleanup_DeletesOnlyWhatWasConfirmed(t *testing.T) {
	dir := testutil.TempGitRepoWithCommit(t)
	runGit(t, dir, "checkout", "-B", "main")
	runGit(t, dir, "branch", "shown")
	runGit(t, dir, "branch", "moved")

	preview := cleanupStale(t, BulkCleanupOptions{Directory: dir, DryRun: true})
	if len(preview.Branches) != 2 {
		t.Fatalf("preview = %v, want shown and moved", preview.DeletedBranches)
	}

	runGit(t, dir, "branch", "later")
	runGit(t, dir, "checkout", "moved")
	runGit(t, dir, "commit", "--allow-empty", "-m", "new work")
	runGit(t, dir, "checkout", "main")

	got := cleanupStale(t, BulkCleanupOptions{
		Directory: dir,
		Confirmed: map[string][]CleanupBranchEntry{preview.Path: preview.Branches},
	})

	if !slices.Equal(got.DeletedBranches, []string{"shown"}) {
		t.Errorf("deleted %v, want only shown", got.DeletedBranches)
	}
	if len(got.FailedBranches) != 1 || got.FailedBranches[0].Name != "moved" {
		t.Errorf("failed = %+v, want moved", got.FailedBranches)
	}
	if !strings.Contains(got.Message, "1 more became eligible") {
		t.Errorf("message = %q, want the branch that was kept", got.Message)
	}
	left := strings.Fields(gitOut(t, dir, "for-each-ref", "--format=%(refname:short)", "refs/heads/"))
	if !slices.Equal(left, []string{"later", "main", "moved"}) {
		t.Errorf("branches left = %v, want later, main and moved", left)
	}
}

func TestBulkCleanup_RepositoryMissingFromConfirmationLosesNothing(t *testing.T) {
	dir := testutil.TempGitRepoWithCommit(t)
	runGit(t, dir, "checkout", "-B", "main")
	runGit(t, dir, "branch", "unseen")

	got := cleanupStale(t, BulkCleanupOptions{Directory: dir, Confirmed: map[string][]CleanupBranchEntry{}})

	if got.Status != StatusNothingToDo || len(got.DeletedBranches) != 0 {
		t.Errorf("status = %s, deleted = %v, want nothing", got.Status, got.DeletedBranches)
	}
	gitOut(t, dir, "rev-parse", "--verify", "refs/heads/unseen")
}

// `git branch --merged` prints "(HEAD detached at ...)" and "+ name" lines.
func TestGetMergedBranchesListsOnlyBranchNames(t *testing.T) {
	c, ok := NewClient().(*client)
	if !ok {
		t.Fatal("NewClient did not return *client")
	}
	dir := testutil.TempGitRepoWithCommit(t)
	runGit(t, dir, "checkout", "-B", "main")
	runGit(t, dir, "branch", "merged")
	runGit(t, dir, "worktree", "add", "-b", "elsewhere", t.TempDir()+"/wt")
	runGit(t, dir, "checkout", "--detach")

	got, err := c.getMergedBranches(context.Background(), dir, "main")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, []string{"elsewhere", "merged"}) {
		t.Errorf("merged = %q, want elsewhere and merged", got)
	}
}
