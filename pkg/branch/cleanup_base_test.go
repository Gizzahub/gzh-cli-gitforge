// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package branch

import (
	"context"
	"slices"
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
