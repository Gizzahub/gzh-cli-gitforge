// Copyright (c) 2025 Gizzahub
// SPDX-License-Identifier: MIT

package reposync

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/gizzahub/gzh-cli-gitforge/pkg/provider"
)

func TestForgePlanner_OrphanCleanupBySubgroupMode(t *testing.T) {
	tests := []struct {
		name    string
		mode    string
		include []string
		forge   []string // full names the forge lists
		local   []string // repositories present below the target directory
		want    []string // deleted paths below the target directory
	}{
		{
			name:  "nested keeps the subgroup of an expected repository",
			mode:  "nested",
			forge: []string{"org/sub/repo"},
			local: []string{"sub/repo"},
		},
		{
			name:  "nested keeps every ancestor of a deep repository",
			mode:  "nested",
			forge: []string{"org/a/b/c/repo"},
			local: []string{"a/b/c/repo"},
		},
		{
			name:    "nested keeps the subgroup of a filtered out repository",
			mode:    "nested",
			include: []string{"^api$"},
			forge:   []string{"org/api", "org/sub/web"},
			local:   []string{"api", "sub/web"},
		},
		{
			name:  "nested deletes a top-level directory without expected repositories",
			mode:  "nested",
			forge: []string{"org/sub/repo"},
			local: []string{"sub/repo", "gone/repo", "subgroup/repo"},
			want:  []string{"gone", "subgroup"},
		},
		{
			name:  "nested leaves an orphan inside an expected subgroup",
			mode:  "nested",
			forge: []string{"org/sub/repo"},
			local: []string{"sub/repo", "sub/gone"},
		},
		{
			name:  "nested keeps a checkout made at the top level before the mode change",
			mode:  "nested",
			forge: []string{"org/sub/repo"},
			local: []string{"sub/repo", "repo"},
		},
		{
			name:  "flat keeps joined names and deletes orphans",
			mode:  "flat",
			forge: []string{"org/sub/repo", "org/top"},
			local: []string{"sub-repo", "top", "gone", "sub/repo"},
			want:  []string{"gone", "sub"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			mkLocalRepos(t, root, tt.local)

			got := planDeletes(t, ForgePlannerConfig{
				TargetPath:            root,
				IncludeSubgroups:      true,
				SubgroupMode:          tt.mode,
				FilterIncludePatterns: tt.include,
			}, tt.forge, root)

			want := make([]string, 0, len(tt.want))
			for _, name := range tt.want {
				want = append(want, filepath.Join(root, name))
			}
			if !slices.Equal(got, want) {
				t.Errorf("deletes = %v, want %v", got, want)
			}
		})
	}
}

// The target path and the cleanup root may spell the same directory
// differently. That must not turn expected repositories into orphans.
func TestForgePlanner_OrphanCleanupMixedPathSpelling(t *testing.T) {
	base := t.TempDir()
	t.Chdir(base)
	// The working directory may resolve symlinks that TempDir does not.
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	mkLocalRepos(t, base, []string{"repos/sub/repo", "repos/top", "repos/gone"})
	absolute := filepath.Join(cwd, "repos")

	tests := []struct {
		name, target, root, want string
	}{
		{"relative target, absolute root", "repos", absolute, filepath.Join(absolute, "gone")},
		{"absolute target, relative root", absolute, "./repos/", filepath.Join("repos", "gone")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := planDeletes(t, ForgePlannerConfig{
				TargetPath:       tt.target,
				IncludeSubgroups: true,
				SubgroupMode:     "nested",
			}, []string{"org/sub/repo", "org/top"}, tt.root)

			if !slices.Equal(got, []string{tt.want}) {
				t.Errorf("deletes = %v, want [%s]", got, tt.want)
			}
		})
	}
}

// A case-insensitive file system lists "sub" although "Sub" also opens it.
func TestForgePlanner_OrphanCleanupKeepsCaseVariant(t *testing.T) {
	root := t.TempDir()
	mkLocalRepos(t, root, []string{"sub/repo"})
	if _, err := os.Stat(filepath.Join(root, "Sub")); err != nil {
		t.Skip("file system is case-sensitive")
	}

	got := planDeletes(t, ForgePlannerConfig{
		TargetPath:       root,
		IncludeSubgroups: true,
		SubgroupMode:     "nested",
	}, []string{"org/Sub/repo"}, root)
	if len(got) != 0 {
		t.Errorf("deletes = %v, want none", got)
	}
}

// A symbolic link on the way to an expected repository must not turn the
// directory that really holds the repository into an orphan.
func TestForgePlanner_OrphanCleanupKeepsSymlinkTargets(t *testing.T) {
	tests := []struct {
		name  string
		mode  string
		forge string
		local string // repository present besides the orphan "gone"
		link  string
		to    string // link target, relative to the directory of the link
	}{
		{"subgroup link", "nested", "org/sub/repo", "real/repo", "sub", "real"},
		{"repository link", "nested", "org/sub/repo", "store", "sub/repo", "../store"},
		{"inner subgroup link", "nested", "org/a/b/repo", "other/repo", "a/b", "../other"},
		{"link into a deeper directory", "nested", "org/sub/repo", "real/inner/repo", "sub", "real/inner"},
		{"flat link into a deeper directory", "flat", "org/repo", "store/inner", "repo", "store/inner"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			mkLocalRepos(t, root, []string{tt.local, "gone"})
			link := filepath.Join(root, tt.link)
			if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(tt.to, link); err != nil {
				t.Skipf("symbolic links unavailable: %v", err)
			}

			got := planDeletes(t, ForgePlannerConfig{
				TargetPath:       root,
				IncludeSubgroups: true,
				SubgroupMode:     tt.mode,
			}, []string{tt.forge}, root)
			if want := []string{filepath.Join(root, "gone")}; !slices.Equal(got, want) {
				t.Errorf("deletes = %v, want %v", got, want)
			}
		})
	}
}

// An expected path that cannot be resolved stops the whole plan, because the
// directories to keep are then unknown.
func TestForgePlanner_OrphanCleanupStopsOnUnresolvablePath(t *testing.T) {
	root := t.TempDir()
	mkLocalRepos(t, root, []string{"gone"})
	if err := os.Symlink("sub", filepath.Join(root, "sub")); err != nil {
		t.Skipf("symbolic links unavailable: %v", err)
	}
	planner := NewForgePlanner(&mockForgeProvider{
		name:     "gitea",
		orgRepos: []*provider.Repository{{Name: "repo", FullName: "org/sub/repo"}},
	}, ForgePlannerConfig{
		TargetPath:       root,
		Organization:     "org",
		IncludeSubgroups: true,
		SubgroupMode:     "nested",
	})

	plan, err := planner.Plan(context.Background(), PlanRequest{
		Options: PlanOptions{CleanupOrphans: true, Roots: []string{root}},
	})
	if err == nil {
		t.Fatal("Plan() error = nil, want an error for the link loop")
	}
	if len(plan.Actions) != 0 {
		t.Errorf("actions = %v, want none", plan.Actions)
	}
}

func mkLocalRepos(t *testing.T, root string, paths []string) {
	t.Helper()
	for _, path := range paths {
		if err := os.MkdirAll(filepath.Join(root, path, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

// planDeletes returns the paths Plan would delete, in directory order.
func planDeletes(t *testing.T, cfg ForgePlannerConfig, fullNames []string, root string) []string {
	t.Helper()
	cfg.Organization = "org"
	repos := make([]*provider.Repository, 0, len(fullNames))
	for _, fullName := range fullNames {
		repos = append(repos, &provider.Repository{Name: filepath.Base(fullName), FullName: fullName})
	}
	planner := NewForgePlanner(&mockForgeProvider{name: "gitea", orgRepos: repos}, cfg)

	plan, err := planner.Plan(context.Background(), PlanRequest{
		Options: PlanOptions{CleanupOrphans: true, Roots: []string{root}},
	})
	if err != nil {
		t.Fatalf("Plan() error = %v", err)
	}

	deletes := []string{}
	for _, action := range plan.Actions {
		if action.Type == ActionDelete {
			deletes = append(deletes, action.Repo.TargetPath)
		}
	}
	return deletes
}
