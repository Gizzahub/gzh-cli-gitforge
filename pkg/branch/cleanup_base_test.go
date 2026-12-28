// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package branch

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gizzahub/gzh-cli-gitforge/internal/testutil"
	"github.com/gizzahub/gzh-cli-gitforge/pkg/repository"
)

func TestCleanupService_AnalyzeKeepsItsBase(t *testing.T) {
	dir := testutil.TempGitRepoWithCommit(t)
	gitCommit(t, dir, "checkout", "-B", "main")
	gitCommit(t, dir, "branch", "integ")
	gitCommit(t, dir, "branch", "topic")
	gitCommit(t, dir, "remote", "add", "origin", "unused")
	gitCommit(t, dir, "update-ref", "refs/remotes/origin/integ", "HEAD")

	for _, base := range []string{"integ", "refs/heads/integ", "origin/integ"} {
		for _, opts := range []AnalyzeOptions{
			{BaseBranch: base, IncludeMerged: true, IncludeRemote: true},
			{BaseBranch: base, IncludeStale: true, StaleThreshold: 1},
		} {
			report, err := NewCleanupService().Analyze(context.Background(), &repository.Repository{Path: dir}, opts)
			if err != nil {
				t.Fatal(err)
			}
			got := namesOf(append(report.Merged, report.Stale...))
			if !slices.Equal(got, []string{"topic"}) {
				t.Errorf("base %s, merged %v: selected %v, want only topic", base, opts.IncludeMerged, got)
			}
			if !slices.Contains(namesOf(report.Protected), "integ") {
				t.Errorf("base %s: protected = %v, want integ", base, namesOf(report.Protected))
			}
		}
	}
}

func TestCleanupService_AnalyzeRefusesUnresolvedBase(t *testing.T) {
	dir := testutil.TempGitRepoWithCommit(t)
	gitCommit(t, dir, "branch", "-M", "trunk")
	gitCommit(t, dir, "branch", "topic")
	repo := &repository.Repository{Path: dir}

	for name, opts := range map[string]AnalyzeOptions{
		"merged":     {IncludeMerged: true},
		"stale":      {IncludeStale: true, StaleThreshold: 1},
		"gone":       {IncludeGone: true},
		"superseded": {IncludeSuperseded: true},
	} {
		opts.BaseBranch = "missing"
		if _, err := NewCleanupService().Analyze(context.Background(), repo, opts); err == nil || !strings.Contains(err.Error(), `"missing"`) {
			t.Errorf("%s: error = %v, want one that names the base", name, err)
		}
	}

	// Non-canonical does not use the base, and a base nobody typed is no typo.
	for name, opts := range map[string]AnalyzeOptions{
		"non-canonical": {BaseBranch: "missing", IncludeNonCanonical: true},
		"detected":      {IncludeStale: true, StaleThreshold: 1},
	} {
		if _, err := NewCleanupService().Analyze(context.Background(), repo, opts); err != nil {
			t.Errorf("%s: error = %v, want none", name, err)
		}
	}
}

// The prune that gone runs first takes away the ref that the base names.
func TestCleanupService_AnalyzeRefusesBaseThatItsPruneDropped(t *testing.T) {
	remote := filepath.Join(t.TempDir(), "remote.git")
	gitCommit(t, t.TempDir(), "init", "--bare", remote)
	dir := testutil.TempGitRepoWithCommit(t)
	gitCommit(t, dir, "checkout", "-B", "main")
	gitCommit(t, dir, "branch", "integ")
	gitCommit(t, dir, "remote", "add", "origin", remote)
	gitCommit(t, dir, "push", "-u", "origin", "main", "integ")
	gitCommit(t, remote, "update-ref", "-d", "refs/heads/integ")

	for range 2 {
		_, err := NewCleanupService().Analyze(context.Background(), &repository.Repository{Path: dir},
			AnalyzeOptions{BaseBranch: "origin/integ", IncludeGone: true})
		if err == nil || !strings.Contains(err.Error(), "origin/integ") {
			t.Errorf("error = %v, want one that names the base", err)
		}
	}
}

// What git checkout TOPIC leaves behind on a filesystem that ignores case.
func TestCleanupService_AnalyzeKeepsCurrentBranchInAnyCase(t *testing.T) {
	dir := testutil.TempGitRepoWithCommit(t)
	gitCommit(t, dir, "checkout", "-B", "main")
	gitCommit(t, dir, "branch", "topic")
	gitCommit(t, dir, "branch", "other")
	gitCommit(t, dir, "symbolic-ref", "HEAD", "refs/heads/TOPIC")

	// With core.bare set, git worktree list does not name the branch.
	for _, bare := range []string{"false", "true"} {
		gitCommit(t, dir, "config", "core.bare", bare)
		report, err := NewCleanupService().Analyze(context.Background(), &repository.Repository{Path: dir},
			AnalyzeOptions{BaseBranch: "main", IncludeMerged: true, IncludeStale: true, StaleThreshold: 1})
		if err != nil {
			t.Fatal(err)
		}
		if got := namesOf(append(report.Merged, report.Stale...)); !slices.Equal(got, []string{"other"}) {
			t.Errorf("core.bare %s: selected %v, want only other", bare, got)
		}
	}
}

func TestCleanupService_AnalyzeKeepsBranchOfLinkedWorktreeInAnyCase(t *testing.T) {
	dir := testutil.TempGitRepoWithCommit(t)
	gitCommit(t, dir, "checkout", "-B", "main")
	gitCommit(t, dir, "branch", "topic")
	gitCommit(t, dir, "branch", "other")
	linked := filepath.Join(t.TempDir(), "linked")
	gitCommit(t, dir, "worktree", "add", "--detach", linked)
	gitCommit(t, linked, "symbolic-ref", "HEAD", "refs/heads/TOPIC")

	report, err := NewCleanupService().Analyze(context.Background(), &repository.Repository{Path: dir},
		AnalyzeOptions{BaseBranch: "main", IncludeMerged: true, IncludeStale: true, StaleThreshold: 1})
	if err != nil {
		t.Fatal(err)
	}
	if got := namesOf(append(report.Merged, report.Stale...)); !slices.Equal(got, []string{"other"}) {
		t.Errorf("selected %v, want only other", got)
	}
	if got := namesOf(report.Protected); !slices.Contains(got, "topic") {
		t.Errorf("protected = %v, want topic", got)
	}
}

// The branch or the base can change between Analyze and Execute, which deletes
// with -D and so without git's own check.
func TestCleanupService_ExecuteChecksAgain(t *testing.T) {
	merged := AnalyzeOptions{BaseBranch: "integ", IncludeMerged: true}
	stale := AnalyzeOptions{BaseBranch: "integ", IncludeStale: true, StaleThreshold: 1}
	move := func(t *testing.T, dir string, _ *CleanupReport) {
		t.Helper()
		gitCommit(t, dir, "update-ref", "refs/heads/topic", "refs/heads/release/new")
	}
	tests := []struct {
		name   string
		opts   AnalyzeOptions
		change func(t *testing.T, dir string, report *CleanupReport)
		want   string // in the refusal; empty when topic is deleted
	}{
		{"merged, unchanged", merged, func(*testing.T, string, *CleanupReport) {}, ""},
		{"stale, unchanged", stale, func(*testing.T, string, *CleanupReport) {}, ""},
		{"merged, branch moved", merged, move, "moved"},
		{"stale, branch moved", stale, move, "moved"},
		{"merged, linked worktree now uses equal name", merged, func(t *testing.T, dir string, _ *CleanupReport) {
			t.Helper()
			linked := filepath.Join(t.TempDir(), "linked")
			gitCommit(t, dir, "worktree", "add", "--detach", linked, "topic")
			gitCommit(t, linked, "symbolic-ref", "HEAD", "refs/heads/TOPIC")
		}, repository.InUseReason},
		{"stale, worktree state now unreadable", stale, func(t *testing.T, dir string, _ *CleanupReport) {
			t.Helper()
			if err := os.Mkdir(filepath.Join(dir, ".git", "BISECT_START"), 0o700); err != nil {
				t.Fatal(err)
			}
		}, "BISECT_START"},
		{"merged, base rewound", merged, func(t *testing.T, dir string, _ *CleanupReport) {
			t.Helper()
			gitCommit(t, dir, "update-ref", "refs/heads/integ", "refs/heads/main")
		}, "integ"},
		{"merged, base not named", merged, func(_ *testing.T, _ string, report *CleanupReport) {
			report.MergedInto = ""
		}, "MergedInto"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := testutil.TempGitRepoWithCommit(t)
			gitCommit(t, dir, "checkout", "-B", "main")
			gitCommit(t, dir, "checkout", "-b", "integ")
			gitCommit(t, dir, "commit", "--allow-empty", "-m", "work")
			gitCommit(t, dir, "branch", "topic")
			gitCommit(t, dir, "checkout", "-b", "release/new")
			gitCommit(t, dir, "commit", "--allow-empty", "-m", "new work")
			gitCommit(t, dir, "checkout", "main")
			repo := &repository.Repository{Path: dir}
			svc := NewCleanupService()

			report, err := svc.Analyze(context.Background(), repo, tt.opts)
			if err != nil {
				t.Fatal(err)
			}
			tt.change(t, dir, report)
			result, err := svc.Execute(context.Background(), repo, report, ExecuteOptions{Force: true, Confirm: true})
			if err != nil {
				t.Fatal(err)
			}
			if tt.want == "" {
				if !slices.Equal(result.Deleted, []string{"topic"}) || len(result.Failed) != 0 {
					t.Errorf("deleted %v, failed %+v, want topic deleted", result.Deleted, result.Failed)
				}
				return
			}
			if len(result.Deleted) != 0 || len(result.Failed) != 1 || !strings.Contains(result.Failed[0].Err.Error(), tt.want) {
				t.Errorf("deleted %v, failed %+v, want topic refused with %q", result.Deleted, result.Failed, tt.want)
			}
			gitCommit(t, dir, "rev-parse", "--verify", "refs/heads/topic")
		})
	}
}
