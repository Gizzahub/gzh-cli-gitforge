// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package repository

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gizzahub/gzh-cli-gitforge/internal/testutil"
)

func cleanupWith(t *testing.T, opts BulkCleanupOptions) RepositoryCleanupResult {
	t.Helper()
	result, err := NewClient().BulkCleanup(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Repositories) != 1 {
		t.Fatalf("processed %d repositories, want 1", len(result.Repositories))
	}
	return result.Repositories[0]
}

// The local main has not caught up and topic tracks nothing, so git branch -d
// refuses topic although origin/main holds its commit.
func TestBulkCleanup_DeletesBranchMergedOnServer(t *testing.T) {
	dir := topicMergedOnServer(t)
	runGit(t, dir, "fetch")
	runGit(t, dir, "branch", "--unset-upstream", "topic")

	got := cleanupWith(t, BulkCleanupOptions{Directory: dir, IncludeMerged: true, BaseBranch: "origin/main"})
	if !slices.Equal(got.DeletedBranches, []string{"topic"}) || len(got.FailedBranches) != 0 {
		t.Errorf("deleted %v, failed %+v, want topic deleted", got.DeletedBranches, got.FailedBranches)
	}
}

// The base holds topic's commit now, but only this run keeps the base itself, so
// git's own check has to stay and topic has to survive.
func TestBulkCleanup_KeepsBranchMergedIntoUnprotectedBase(t *testing.T) {
	tests := []struct {
		name  string
		opts  BulkCleanupOptions
		setup [][]string // git commands
	}{
		{name: "base is a bare commit", opts: BulkCleanupOptions{BaseBranch: "integ~0"}},
		{name: "base is stale", opts: BulkCleanupOptions{BaseBranch: "integ", IncludeStale: true, StaleThreshold: 1}},
		{
			name: "upstream of base is gone", opts: BulkCleanupOptions{BaseBranch: "integ", IncludeGone: true},
			setup: [][]string{{"push", "origin", "--delete", "integ"}},
		},
		{name: "base is a remote branch", opts: BulkCleanupOptions{BaseBranch: "origin/integ", DeleteRemote: true}},
		{
			name: "base is ORIG_HEAD", opts: BulkCleanupOptions{BaseBranch: "ORIG_HEAD"},
			setup: [][]string{{"update-ref", "ORIG_HEAD", "integ"}},
		},
		{
			// topic's upstream does not hold it, so git's own check refuses it
			// although the detached HEAD does.
			name: "base is a detached HEAD", opts: BulkCleanupOptions{BaseBranch: "HEAD"},
			setup: [][]string{{"branch", "--set-upstream-to=origin/main", "topic"}, {"checkout", "--detach", "integ"}},
		},
		{name: "base is an ordinary branch nothing deletes", opts: BulkCleanupOptions{BaseBranch: "integ", ProtectPatterns: []string{"integ"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			remote := t.TempDir()
			runGit(t, remote, "init", "--bare")
			dir := testutil.TempGitRepoWithCommit(t)
			runGit(t, dir, "checkout", "-B", "main")
			runGit(t, dir, "remote", "add", "origin", remote)
			runGit(t, dir, "checkout", "-b", "topic")
			runGit(t, dir, "commit", "--allow-empty", "-m", "work")
			runGit(t, dir, "checkout", "-b", "integ")
			runGit(t, dir, "commit", "--allow-empty", "-m", "integrate")
			runGit(t, dir, "checkout", "main")
			runGit(t, dir, "push", "-u", "origin", "main", "integ")
			for _, args := range tt.setup {
				runGit(t, dir, args...)
			}

			opts := tt.opts
			opts.Directory, opts.IncludeMerged = dir, true
			got := cleanupWith(t, opts)
			i := slices.IndexFunc(got.FailedBranches, func(f CleanupFailureEntry) bool {
				return f.Name == "topic" && f.Location == branchLocationLocal
			})
			if i < 0 {
				t.Errorf("failed = %+v, want the local topic", got.FailedBranches)
			} else if msg := got.FailedBranches[i].Error; strings.Contains(msg, "branch -D") {
				t.Errorf("error = %q, want no advice to force the delete", msg)
			}
			if !refExists(t, dir, "refs/heads/topic") {
				t.Error("topic was deleted although its base may not last")
			}
		})
	}
}

// Two worktrees of one repository are scanned as two repositories. The one on
// integ keeps it as its current branch; the other has to keep it as the base.
func TestBulkCleanup_KeepsBaseCheckedOutInAnotherWorktree(t *testing.T) {
	remote := t.TempDir()
	runGit(t, remote, "init", "--bare")
	root := t.TempDir()
	dir := filepath.Join(root, "w")
	runGit(t, root, "clone", remote, dir)
	runGit(t, dir, "config", "user.name", "Test User")
	runGit(t, dir, "config", "user.email", "test@example.com")
	runGit(t, dir, "checkout", "-B", "main")
	runGit(t, dir, "commit", "--allow-empty", "-m", "base")
	runGit(t, dir, "branch", "integ")
	runGit(t, dir, "checkout", "-b", "topic")
	runGit(t, dir, "commit", "--allow-empty", "-m", "work")
	runGit(t, dir, "push", "origin", "main", "topic:integ")
	runGit(t, dir, "checkout", "main")
	runGit(t, dir, "worktree", "add", filepath.Join(root, "a-integ"), "integ")

	// One at a time, so the worktree on integ goes first.
	result, err := NewClient().BulkCleanup(context.Background(), BulkCleanupOptions{
		Directory: root, Parallel: 1, IncludeMerged: true, DeleteRemote: true, BaseBranch: "origin/integ",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Repositories) != 2 {
		t.Fatalf("processed %d repositories, want 2", len(result.Repositories))
	}
	for _, repo := range result.Repositories {
		if slices.ContainsFunc(repo.FailedBranches, func(f CleanupFailureEntry) bool { return f.Name == "integ" }) {
			t.Errorf("%s tried to delete the base: %+v", repo.Path, repo.FailedBranches)
		}
	}
	if !refExists(t, remote, "refs/heads/integ") || !refExists(t, dir, "refs/heads/integ") {
		t.Error("the base was deleted")
	}
	if !refExists(t, dir, "refs/heads/topic") {
		t.Error("topic was deleted although nothing protects its base for good")
	}
}

func TestProtectedBase(t *testing.T) {
	dir := testutil.TempGitRepoWithCommit(t)
	runGit(t, dir, "checkout", "-B", "main")
	for _, ref := range []string{
		"refs/heads/integ", "refs/heads/release/1", "refs/tags/v1",
		"refs/remotes/origin/main", "refs/remotes/origin/integ", "refs/remotes/other/main",
	} {
		runGit(t, dir, "update-ref", ref, "HEAD")
	}
	// Packed, hotfix/1 and Hotfix/1 can coexist on a filesystem that ignores case.
	runGit(t, dir, "update-ref", "refs/heads/hotfix/1", "HEAD")
	runGit(t, dir, "pack-refs", "--all")
	runGit(t, dir, "update-ref", "refs/heads/Hotfix/1", "HEAD")
	runGit(t, dir, "update-ref", "refs/heads/Develop", "HEAD")
	runGit(t, dir, "update-ref", "refs/remotes/origin/Develop", "HEAD")
	c, ok := NewClient().(*client)
	if !ok {
		t.Fatal("NewClient did not return *client")
	}
	tests := []struct {
		base string
		opts BulkCleanupOptions
		want string
	}{
		{base: "main", want: "refs/heads/main"},
		{base: "HEAD", want: "refs/heads/main"},
		{base: "release/1", want: "refs/heads/release/1"},
		{base: "origin/main", want: "refs/remotes/origin/main"},
		{base: "integ"},
		{base: "origin/integ"},
		{base: "other/main"},
		{base: "v1"},
		{base: "main~0"},
		{base: "missing"},
		{base: "hotfix/1"},
		{base: "develop"},
		{base: "Develop", want: "refs/heads/Develop"},
		{base: "origin/Develop", want: "refs/remotes/origin/Develop"},
		{base: "Hotfix/1"},
		{base: "origin/develop"},
		{base: "main", opts: BulkCleanupOptions{IncludeNonCanonical: true}},
	}
	for _, tt := range tests {
		if got := c.protectedBase(context.Background(), dir, "", tt.base, tt.opts); got != tt.want {
			t.Errorf("protectedBase(%q, nonCanonical=%v) = %q, want %q", tt.base, tt.opts.IncludeNonCanonical, got, tt.want)
		}
	}
}

// The base or the branch can change between the classification and the delete.
func TestDeleteCleanupBranch_ChecksAgain(t *testing.T) {
	moved := []string{"update-ref", "refs/heads/topic", "refs/heads/other"}
	tests := []struct {
		name       string
		reason     string
		mergedInto string
		change     []string
		want       string
	}{
		{"branch moved", "merged", "origin/main", moved, "moved"},
		{"base rewound", "merged", "origin/main", []string{"update-ref", "refs/remotes/origin/main", "refs/heads/main"}, "origin/main"},
		{"stale branch moved", "stale", "", moved, "moved"},
		{"gone branch moved", "gone", "", moved, "moved"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := topicMergedOnServer(t)
			runGit(t, dir, "fetch")
			runGit(t, dir, "branch", "--unset-upstream", "topic")
			runGit(t, dir, "checkout", "-b", "other")
			runGit(t, dir, "commit", "--allow-empty", "-m", "other work")
			runGit(t, dir, "checkout", "main")
			b := branchInfo{
				name: "topic", reason: tt.reason, location: branchLocationLocal,
				sha: gitOut(t, dir, "rev-parse", "topic"), mergedInto: tt.mergedInto,
			}
			runGit(t, dir, tt.change...)

			c, ok := NewClient().(*client)
			if !ok {
				t.Fatal("NewClient did not return *client")
			}
			err := c.deleteCleanupBranch(context.Background(), dir, DefaultRemoteName, b)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %v, want one that names %q", err, tt.want)
			}
			if !refExists(t, dir, "refs/heads/topic") {
				t.Error("topic was deleted")
			}
		})
	}
}
