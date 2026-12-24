// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package repository

import (
	"context"
	"strings"
	"testing"

	"github.com/gizzahub/gzh-cli-gitforge/internal/testutil"
)

func cleanupOne(t *testing.T, dir, base string) RepositoryCleanupResult {
	t.Helper()
	result, err := NewClient().BulkCleanup(context.Background(), BulkCleanupOptions{
		Directory: dir, BaseBranch: base, IncludeMerged: true, DryRun: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Repositories) != 1 {
		t.Fatalf("processed %d repositories, want 1", len(result.Repositories))
	}
	return result.Repositories[0]
}

// A listing git could not produce must not read as "No branches to clean up".
func TestBulkCleanup_FailedListingIsAnError(t *testing.T) {
	got := cleanupOne(t, testutil.TempGitRepoWithCommit(t), "no-such-base")

	if got.Status != StatusError || got.Error == nil {
		t.Fatalf("status = %s, error = %v, want an error", got.Status, got.Error)
	}
	if !strings.Contains(got.Message, "no-such-base") {
		t.Errorf("message = %q, want the reason", got.Message)
	}
}

func TestBulkCleanup_RepositoryWithoutCommitsHasNothingToDo(t *testing.T) {
	if got := cleanupOne(t, testutil.TempGitRepo(t), ""); got.Status != StatusNothingToDo {
		t.Errorf("status = %s, error = %v, want %s", got.Status, got.Error, StatusNothingToDo)
	}
}

func TestDisplayBranch(t *testing.T) {
	c, ok := NewClient().(*client)
	if !ok {
		t.Fatal("NewClient did not return *client")
	}
	ctx := context.Background()

	unborn := testutil.TempGitRepo(t)
	runGit(t, unborn, "symbolic-ref", "HEAD", "refs/heads/first")
	if got := c.displayBranch(ctx, unborn); got != "first" {
		t.Errorf("without commits: branch = %q, want first", got)
	}

	detached := testutil.TempGitRepoWithCommit(t)
	runGit(t, detached, "checkout", "--detach")
	if got := c.displayBranch(ctx, detached); got != "HEAD" {
		t.Errorf("detached: branch = %q, want HEAD", got)
	}

	if got := c.displayBranch(ctx, t.TempDir()); got != "" {
		t.Errorf("outside a repository: branch = %q, want empty", got)
	}
}
