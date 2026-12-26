// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package repository

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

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

// New work usually ends a branch's eligibility, so it is not a candidate any
// more when the run compares tips. It still has to be reported.
func TestBulkCleanup_ReportsConfirmedBranchThatIsNoLongerEligible(t *testing.T) {
	tests := []struct {
		name string
		opts BulkCleanupOptions
	}{
		{name: "merged", opts: BulkCleanupOptions{IncludeMerged: true}},
		{name: "stale", opts: BulkCleanupOptions{IncludeStale: true, StaleThreshold: 30 * 24 * time.Hour}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := testutil.TempGitRepoWithCommit(t)
			runGit(t, dir, "checkout", "-B", "main")
			t.Setenv("GIT_COMMITTER_DATE", "2020-01-01T00:00:00Z")
			runGit(t, dir, "commit", "--allow-empty", "-m", "old")
			for _, name := range []string{"shown", "moved", "removed"} {
				runGit(t, dir, "branch", name)
			}

			opts := tt.opts
			opts.Directory, opts.DryRun = dir, true
			preview, err := NewClient().BulkCleanup(context.Background(), opts)
			if err != nil {
				t.Fatal(err)
			}
			if n := len(preview.Repositories[0].Branches); n != 3 {
				t.Fatalf("preview lists %d branches, want 3", n)
			}

			t.Setenv("GIT_COMMITTER_DATE", time.Now().Format(time.RFC3339))
			runGit(t, dir, "checkout", "moved")
			runGit(t, dir, "commit", "--allow-empty", "-m", "new work")
			runGit(t, dir, "checkout", "main")
			runGit(t, dir, "branch", "-D", "removed")

			opts.DryRun = false
			opts.Confirmed = map[string][]CleanupBranchEntry{
				preview.Repositories[0].Path: preview.Repositories[0].Branches,
			}
			result, err := NewClient().BulkCleanup(context.Background(), opts)
			if err != nil {
				t.Fatal(err)
			}
			got := result.Repositories[0]
			if !slices.Equal(got.DeletedBranches, []string{"shown"}) {
				t.Errorf("deleted %v, want only shown", got.DeletedBranches)
			}
			if len(got.FailedBranches) != 1 || got.FailedBranches[0].Name != "moved" {
				t.Errorf("failed = %+v, want only moved", got.FailedBranches)
			}
			gitOut(t, dir, "rev-parse", "--verify", "refs/heads/moved")
		})
	}
}

func TestBulkCleanup_ReportsConfirmedRemoteBranchThatIsNoLongerMerged(t *testing.T) {
	remote := t.TempDir()
	runGit(t, remote, "init", "--bare")
	dir := testutil.TempGitRepoWithCommit(t)
	runGit(t, dir, "checkout", "-B", "main")
	runGit(t, dir, "remote", "add", "origin", remote)
	runGit(t, dir, "push", "-u", "origin", "main", "main:moved")

	opts := BulkCleanupOptions{Directory: dir, IncludeMerged: true, DeleteRemote: true, DryRun: true}
	preview, err := NewClient().BulkCleanup(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if b := preview.Repositories[0].Branches; len(b) != 1 || b[0].Location != branchLocationRemote {
		t.Fatalf("preview = %+v, want the remote branch", b)
	}

	runGit(t, dir, "checkout", "--detach")
	runGit(t, dir, "commit", "--allow-empty", "-m", "new work")
	runGit(t, dir, "push", "origin", "HEAD:refs/heads/moved")
	runGit(t, dir, "checkout", "main")

	opts.DryRun = false
	opts.Confirmed = map[string][]CleanupBranchEntry{
		preview.Repositories[0].Path: preview.Repositories[0].Branches,
	}
	result, err := NewClient().BulkCleanup(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	failed := result.Repositories[0].FailedBranches
	if len(failed) != 1 || failed[0].Name != "moved" || failed[0].Location != branchLocationRemote {
		t.Errorf("failed = %+v, want the remote branch", failed)
	}
	gitOut(t, remote, "rev-parse", "--verify", "refs/heads/moved")
}

// Both remotes hold a merged "topic" at the same commit, so only the remote's
// name tells the confirmed branch from the other one.
func TestBulkCleanup_KeepsBranchOnRemoteThatWasNotConfirmed(t *testing.T) {
	dir := testutil.TempGitRepoWithCommit(t)
	runGit(t, dir, "checkout", "-B", "main")
	remotes := map[string]string{"alpha": t.TempDir(), "beta": t.TempDir()}
	for name, path := range remotes {
		runGit(t, path, "init", "--bare")
		runGit(t, dir, "remote", "add", name, path)
		runGit(t, dir, "push", name, "main", "main:topic")
	}

	opts := BulkCleanupOptions{Directory: dir, IncludeMerged: true, DeleteRemote: true, DryRun: true}
	preview, err := NewClient().BulkCleanup(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if b := preview.Repositories[0].Branches; len(b) != 1 || b[0].Remote != "alpha" {
		t.Fatalf("preview = %+v, want topic on alpha", b)
	}

	runGit(t, dir, "config", "branch.main.remote", "beta")

	opts.DryRun = false
	opts.Confirmed = map[string][]CleanupBranchEntry{
		preview.Repositories[0].Path: preview.Repositories[0].Branches,
	}
	result, err := NewClient().BulkCleanup(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	got := result.Repositories[0]
	if len(got.FailedBranches) != 1 || !strings.Contains(got.FailedBranches[0].Error, `now on "beta"`) {
		t.Errorf("failed = %+v, want topic with the changed remote", got.FailedBranches)
	}
	for _, path := range remotes {
		gitOut(t, path, "rev-parse", "--verify", "refs/heads/topic")
	}
}

// The branch does not move, but main no longer contains it: deleting it would
// lose the commit the operator was told is merged.
func TestBulkCleanup_KeepsBranchThatIsNoLongerMerged(t *testing.T) {
	dir := testutil.TempGitRepoWithCommit(t)
	runGit(t, dir, "checkout", "-B", "main")
	runGit(t, dir, "commit", "--allow-empty", "-m", "work")
	runGit(t, dir, "branch", "topic")

	opts := BulkCleanupOptions{Directory: dir, IncludeMerged: true, DryRun: true}
	preview := cleanupStale(t, opts)
	if b := preview.Branches; len(b) != 1 || b[0].Reason != "merged" {
		t.Fatalf("preview = %+v, want topic as merged", b)
	}

	runGit(t, dir, "reset", "--hard", "HEAD~1")

	opts.DryRun = false
	opts.Confirmed = map[string][]CleanupBranchEntry{preview.Path: preview.Branches}
	got := cleanupStale(t, opts)
	if len(got.FailedBranches) != 1 || !strings.Contains(got.FailedBranches[0].Error, "confirmed as merged, now stale") {
		t.Errorf("failed = %+v, want topic with the changed reason", got.FailedBranches)
	}
	gitOut(t, dir, "rev-parse", "--verify", "refs/heads/topic")
}

// topicMergedOnServer returns a clone that has not yet fetched the merge of its
// branch topic into the remote's main.
func topicMergedOnServer(t *testing.T) string {
	t.Helper()
	remote := t.TempDir()
	runGit(t, remote, "init", "--bare")
	dir := testutil.TempGitRepoWithCommit(t)
	runGit(t, dir, "checkout", "-B", "main")
	runGit(t, dir, "remote", "add", "origin", remote)
	runGit(t, dir, "checkout", "-b", "topic")
	runGit(t, dir, "commit", "--allow-empty", "-m", "work")
	runGit(t, dir, "checkout", "main")
	runGit(t, dir, "push", "-u", "origin", "main", "topic")
	runGit(t, remote, "update-ref", "refs/heads/main", "refs/heads/topic")
	return dir
}

// The preview itself fetches for --gone. A merge it brings in has to count for
// the preview too, or the operator is shown an outdated reason.
func TestBulkCleanup_PreviewShowsWhatItsFetchBroughtIn(t *testing.T) {
	opts := BulkCleanupOptions{
		Directory: topicMergedOnServer(t), BaseBranch: "origin/main",
		IncludeMerged: true, IncludeGone: true, DryRun: true,
	}
	preview := cleanupStale(t, opts)
	if b := preview.Branches; len(b) != 1 || b[0].Reason != "merged" {
		t.Fatalf("preview = %+v, want topic as merged", b)
	}
}

// A fetch after the confirmation shows topic to be merged. The operator agreed
// to lose it as stale, so learning that nothing is lost is no reason to refuse.
func TestBulkCleanup_DeletesConfirmedStaleBranchFoundMerged(t *testing.T) {
	dir := topicMergedOnServer(t)
	opts := BulkCleanupOptions{Directory: dir, IncludeMerged: true, BaseBranch: "origin/main", DryRun: true}
	preview := cleanupStale(t, opts)
	if b := preview.Branches; len(b) != 1 || b[0].Reason != "stale" {
		t.Fatalf("preview = %+v, want topic as stale", b)
	}

	runGit(t, dir, "fetch")

	opts.DryRun = false
	opts.Confirmed = map[string][]CleanupBranchEntry{preview.Path: preview.Branches}
	got := cleanupStale(t, opts)
	if !slices.Equal(got.DeletedBranches, []string{"topic"}) || len(got.FailedBranches) != 0 {
		t.Errorf("deleted %v, failed %+v, want topic deleted", got.DeletedBranches, got.FailedBranches)
	}
}

func TestKeepConfirmed_RefusesOnlyALostMerge(t *testing.T) {
	reasons := []string{"merged", nonCanonicalReason, "stale", "gone", "superseded"}
	refused := map[[2]string]bool{
		{"merged", "stale"}: true, {"merged", "gone"}: true, {"merged", "superseded"}: true,
		{nonCanonicalReason, "stale"}: true, {nonCanonicalReason, "gone"}: true, {nonCanonicalReason, "superseded"}: true,
	}
	for _, was := range reasons {
		for _, now := range reasons {
			kept, moved, _ := keepConfirmed(
				[]branchInfo{{name: "topic", location: branchLocationLocal, sha: "a", reason: now}},
				[]CleanupBranchEntry{{Name: "topic", Location: branchLocationLocal, Tip: "a", Reason: was}},
				"origin",
			)
			if want := refused[[2]string{was, now}]; want != (len(moved) == 1) || want == (len(kept) == 1) {
				t.Errorf("%s -> %s: kept %d, refused %d, want refused %v", was, now, len(kept), len(moved), want)
			}
		}
	}
}

// Nothing deleted is already an error status; the base that git could not resolve
// still has to be named.
func TestBulkCleanup_UnresolvedBaseIsNamedNextToOtherFailures(t *testing.T) {
	dir := testutil.TempGitRepoWithCommit(t)
	runGit(t, dir, "checkout", "-B", "main")
	runGit(t, dir, "branch", "moved")
	preview := cleanupStale(t, BulkCleanupOptions{Directory: dir, DryRun: true})

	runGit(t, dir, "checkout", "moved")
	runGit(t, dir, "commit", "--allow-empty", "-m", "new work")
	runGit(t, dir, "checkout", "main")

	got := cleanupStale(t, BulkCleanupOptions{
		Directory: dir, IncludeMerged: true, BaseBranch: "missing",
		Confirmed: map[string][]CleanupBranchEntry{preview.Path: preview.Branches},
	})
	if got.Status != StatusError || len(got.FailedBranches) != 1 {
		t.Fatalf("status = %s, failed = %+v, want an error for moved", got.Status, got.FailedBranches)
	}
	if !strings.Contains(got.Message, `base "missing"`) {
		t.Errorf("message = %q, want the base that selected nothing", got.Message)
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
	// The base is listed too; collectCleanupCandidates is what keeps it.
	if !slices.Equal(got, []string{"elsewhere", "main", "merged"}) {
		t.Errorf("merged = %q, want elsewhere, main and merged", got)
	}
}
