// Copyright (c) 2025 Gizzahub
// SPDX-License-Identifier: MIT

package reposync

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/gizzahub/gzh-cli-gitforge/pkg/provider"
)

func TestForgePlanner_RejectsNamesOutsideTarget(t *testing.T) {
	flat := ForgePlannerConfig{IncludeSubgroups: true, SubgroupMode: "flat"}
	flatDots := ForgePlannerConfig{IncludeSubgroups: true, SubgroupMode: "flat", FlatSeparator: ".."}
	nested := ForgePlannerConfig{IncludeSubgroups: true, SubgroupMode: "nested"}
	unknown := ForgePlannerConfig{IncludeSubgroups: true, SubgroupMode: "other"}

	tests := []struct {
		name     string
		config   ForgePlannerConfig
		repoName string
		fullName string
		want     string // path below the target directory; empty when rejected
	}{
		{"name climbs out", ForgePlannerConfig{}, "../evil", "org/evil", ""},
		{"name is parent", ForgePlannerConfig{}, "..", "org/..", ""},
		{"name is target itself", ForgePlannerConfig{}, ".", "org/.", ""},
		{"name is empty", ForgePlannerConfig{}, "", "org/x", ""},
		{"name is absolute", ForgePlannerConfig{}, "/abs/evil", "org/evil", ""},
		{"unknown mode uses name", unknown, "../evil", "org/evil", ""},
		{"flat single parent", flat, "x", "org/..", ""},
		{"flat separator builds parent", flatDots, "x", "org//", ""},
		{"nested climbs out", nested, "x", "org/../../evil", ""},
		{"nested climbs out late", nested, "x", "org/sub/../../evil", ""},
		{"nested aliases sibling", nested, "x", "org/sub/repo/..", ""},
		{"nested is absolute", nested, "x", "org//abs/evil", ""},
		{"git data of target", ForgePlannerConfig{}, ".git", "org/.git", ""},
		{"git data in upper case", ForgePlannerConfig{}, ".GIT", "org/.GIT", ""},
		{"git data of repository", nested, "x", "org/repo/.git/hooks", ""},
		{"blank name", ForgePlannerConfig{}, " ", "org/x", ""},
		{"target itself with space", ForgePlannerConfig{}, ". ", "org/x", ""},
		{"parent with space", ForgePlannerConfig{}, ".. ", "org/x", ""},
		{"git data with space", ForgePlannerConfig{}, ".git ", "org/x", ""},
		{"git data with no-break space", ForgePlannerConfig{}, ".git\u00a0", "org/x", ""},
		{"git data with trailing dot", ForgePlannerConfig{}, ".git.", "org/x", ""},
		{"git data with trailing dots and space", ForgePlannerConfig{}, ".git. .", "org/x", ""},
		{"git data short name", ForgePlannerConfig{}, "GIT~1", "org/x", ""},
		{"git data stream", ForgePlannerConfig{}, ".git::$INDEX_ALLOCATION", "org/x", ""},
		{"git data with invisible character", ForgePlannerConfig{}, ".g\u200cit", "org/x", ""},
		{"parent with invisible character", ForgePlannerConfig{}, ".\u200c.", "org/x", ""},
		{"parent with backslash", ForgePlannerConfig{}, "..\\evil", "org/x", ""},
		{"git data with backslash", ForgePlannerConfig{}, "repo\\.git\\hooks", "org/x", ""},
		{"drive", ForgePlannerConfig{}, "C:evil", "org/x", ""},
		{"nested parent with backslash", nested, "x", "org/sub/..\\..\\evil", ""},
		{"only dots", ForgePlannerConfig{}, "...", "org/x", ""},
		{"nested git data with trailing dot", nested, "x", "org/repo/.git./hooks", ""},
		{"nested git data with space", nested, "x", "org/repo/.git ", ""},

		{"plain name", ForgePlannerConfig{}, "repo", "org/repo", "repo"},
		{"dots inside name", ForgePlannerConfig{}, "..repo..x", "org/repo", "..repo..x"},
		{"space inside name", ForgePlannerConfig{}, "my repo", "org/x", "my repo"},
		{"trailing dot in name", ForgePlannerConfig{}, "v1.", "org/x", "v1."},
		{"git suffix in name", ForgePlannerConfig{}, "x.git", "org/x", "x.git"},
		{"hidden name", ForgePlannerConfig{}, ".github", "org/.github", ".github"},
		{"flat joins components", flat, "x", "org/../evil", "..-evil"},
		{"nested keeps directories", nested, "x", "org/sub/repo", "sub/repo"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := tt.config
			cfg.Organization = "org"
			cfg.TargetPath = filepath.Join(t.TempDir(), "repos")
			repo := &provider.Repository{Name: tt.repoName, FullName: tt.fullName}
			planner := NewForgePlanner(&mockForgeProvider{name: "gitea", orgRepos: []*provider.Repository{repo}}, cfg)

			plan, err := planner.Plan(context.Background(), PlanRequest{})

			if tt.want == "" {
				if err == nil {
					t.Fatalf("Plan() accepted target %q", plan.Actions[0].Repo.TargetPath)
				}
				if !strings.Contains(err.Error(), strconv.Quote(tt.fullName)) {
					t.Errorf("error %q does not name repository %q", err, tt.fullName)
				}
				return
			}
			if err != nil {
				t.Fatalf("Plan() error = %v", err)
			}
			if got, want := plan.Actions[0].Repo.TargetPath, filepath.Join(cfg.TargetPath, tt.want); got != want {
				t.Errorf("target = %q, want %q", got, want)
			}
		})
	}
}

func TestForgePlanner_AllowsRelativeTargetPath(t *testing.T) {
	repo := &provider.Repository{Name: "repo", FullName: "org/repo"}
	planner := NewForgePlanner(
		&mockForgeProvider{name: "gitea", orgRepos: []*provider.Repository{repo}},
		ForgePlannerConfig{TargetPath: "../repos", Organization: "org"},
	)

	plan, err := planner.Plan(context.Background(), PlanRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := plan.Actions[0].Repo.TargetPath, filepath.Join("..", "repos", "repo"); got != want {
		t.Errorf("target = %q, want %q", got, want)
	}
}

// Cleanup compares directories with every repository the forge reports, also
// those a filter keeps out of the sync, so an unusable name must stop it.
func TestForgePlanner_OrphanCleanupStopsOnUnsafeName(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "local"), 0o755); err != nil {
		t.Fatal(err)
	}
	planner := NewForgePlanner(
		&mockForgeProvider{name: "gitea", orgRepos: []*provider.Repository{
			{Name: "repo", FullName: "org/repo"},
			{Name: "../local", FullName: "org/../local"},
		}},
		ForgePlannerConfig{TargetPath: root, Organization: "org", FilterIncludePatterns: []string{"^repo$"}},
	)

	if _, err := planner.Plan(context.Background(), PlanRequest{}); err != nil {
		t.Fatalf("Plan() without cleanup must ignore an excluded repository: %v", err)
	}

	plan, err := planner.Plan(context.Background(), PlanRequest{
		Options: PlanOptions{CleanupOrphans: true, Roots: []string{root}},
	})
	if err == nil {
		t.Fatal("Plan() with cleanup accepted an unsafe repository name")
	}
	if len(plan.Actions) != 0 {
		t.Errorf("Plan() returned %d actions with the error", len(plan.Actions))
	}
}
