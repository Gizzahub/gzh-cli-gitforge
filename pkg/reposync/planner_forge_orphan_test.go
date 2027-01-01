// Copyright (c) 2025 Gizzahub
// SPDX-License-Identifier: MIT

package reposync

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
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

// A symbolic link on the way to an expected repository must not turn a
// directory it points to, or only passes through, into an orphan.
func TestForgePlanner_OrphanCleanupKeepsSymlinkTargets(t *testing.T) {
	type link struct{ name, to string }
	tests := []struct {
		name  string
		mode  string
		forge string
		local []string // repositories present besides the orphan "gone"
		links []link
	}{
		{"subgroup link", "nested", "org/sub/repo", []string{"real/repo"}, []link{{"sub", "real"}}},
		{"repository link", "nested", "org/sub/repo", []string{"store"}, []link{{"sub/repo", "../store"}}},
		{"inner subgroup link", "nested", "org/a/b/repo", []string{"other/repo"}, []link{{"a/b", "../other"}}},
		{"link into a deeper directory", "nested", "org/sub/repo", []string{"real/inner/repo"}, []link{{"sub", "real/inner"}}},
		{"flat link into a deeper directory", "flat", "org/repo", []string{"store/inner"}, []link{{"repo", "store/inner"}}},
		{"chained links", "nested", "org/sub/repo", []string{"real/repo"}, []link{{"sub", "mid/link"}, {"mid/link", "../real"}}},
		{"flat chained links", "flat", "org/repo", []string{"real"}, []link{{"repo", "mid/link"}, {"mid/link", "../real"}}},
		{"link that leaves a directory again", "nested", "org/sub/repo", []string{"real/repo", "mid"}, []link{{"sub", "mid/../real"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			mkLocalRepos(t, root, append([]string{"gone"}, tt.local...))
			for _, l := range tt.links {
				mkSymlink(t, l.to, filepath.Join(root, l.name))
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

// ".." in a relative target leaves the real working directory, not the symbolic
// link it was entered through.
func TestForgePlanner_OrphanCleanupSymlinkedWorkingDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows resolves .. lexically")
	}
	base := t.TempDir()
	mkLocalRepos(t, base, []string{
		"data/repos/real/inner/repo", "data/repos/gone", "data/ws",
		// The tree a lexical ".." would find.
		"home/repos/real/inner/repo",
	})
	for _, home := range []string{"data", "home"} {
		mkSymlink(t, "real/inner", filepath.Join(base, home, "repos", "sub"))
	}
	mkSymlink(t, "../data/ws", filepath.Join(base, "home", "link"))
	t.Chdir(filepath.Join(base, "home", "link"))

	got := planDeletes(t, ForgePlannerConfig{
		TargetPath:       "../repos",
		IncludeSubgroups: true,
		SubgroupMode:     "nested",
	}, []string{"org/sub/repo"}, "../repos")
	if want := []string{filepath.Join("..", "repos", "gone")}; !slices.Equal(got, want) {
		t.Errorf("deletes = %v, want %v", got, want)
	}
}

// Repositories are cloned below the lexically cleaned target. The directories to
// keep must come from there too, not from where "link/.." leads.
func TestForgePlanner_OrphanCleanupTargetWithLinkParent(t *testing.T) {
	base := t.TempDir()
	mkLocalRepos(t, base, []string{"repos/real/inner/repo", "repos/gone", "other/ws", "other/repos"})
	mkSymlink(t, "real/inner", filepath.Join(base, "repos", "sub"))
	mkSymlink(t, "other/ws", filepath.Join(base, "link"))

	got := planDeletes(t, ForgePlannerConfig{
		TargetPath:       base + filepath.FromSlash("/link/../repos"),
		IncludeSubgroups: true,
		SubgroupMode:     "nested",
	}, []string{"org/sub/repo"}, filepath.Join(base, "repos"))
	if want := []string{filepath.Join(base, "repos", "gone")}; !slices.Equal(got, want) {
		t.Errorf("deletes = %v, want %v", got, want)
	}
}

// An expected path that cannot be resolved stops the whole plan, because the
// directories to keep are then unknown.
func TestForgePlanner_OrphanCleanupStopsOnUnresolvablePath(t *testing.T) {
	root := t.TempDir()
	mkLocalRepos(t, root, []string{"gone"})
	mkSymlink(t, "sub", filepath.Join(root, "sub"))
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

// The commands pass one path as both target and root. The system opens
// "link/../repos" below the parent of the link target, but the paths to delete
// are built from the cleaned form. A directory there that shares its name with a
// listed one, such as "notes", must not be deleted.
func TestForgePlanner_OrphanCleanupRefusesRootWithLinkParent(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows drops link/.. before it follows the link")
	}
	base := t.TempDir()
	mkLocalRepos(t, base, []string{"repos/repo", "repos/notes", "other/ws", "other/repos/notes"})
	mkSymlink(t, filepath.Join("other", "ws"), filepath.Join(base, "link"))

	for _, root := range []string{
		base + "/link/../repos",
		base + "/link/../repos/",
		base + "/link/../missing",
	} {
		t.Run(root[len(base):], func(t *testing.T) {
			planMustFail(t, root, root)
		})
	}
}

// A ".." that does not follow a link is clear and must keep working.
func TestForgePlanner_OrphanCleanupAcceptsRootWithPlainParent(t *testing.T) {
	base := t.TempDir()
	mkLocalRepos(t, base, []string{"repos/repo", "repos/gone", "ws"})

	root := base + filepath.FromSlash("/ws/../repos")
	got := planDeletes(t, ForgePlannerConfig{TargetPath: root}, []string{"org/repo"}, root)
	if want := []string{filepath.Join(base, "repos", "gone")}; !slices.Equal(got, want) {
		t.Errorf("deletes = %v, want %v", got, want)
	}
}

// A root that does not say which directory is meant must not plan anything, even
// when a directory with the literal name "~" holds something to delete.
func TestForgePlanner_OrphanCleanupRefusesUnclearRoot(t *testing.T) {
	work := t.TempDir()
	mkLocalRepos(t, work, []string{"~/repos/notes", "~alice/repos/notes"})
	t.Chdir(work)

	for _, root := range []string{"", "~", "~/repos", "~alice/repos"} {
		t.Run("root "+root, func(t *testing.T) {
			planMustFail(t, root, root)
		})
	}
}

// One unclear root stops the cleanup of the roots before it as well.
func TestForgePlanner_OrphanCleanupChecksAllRootsFirst(t *testing.T) {
	root := t.TempDir()
	mkLocalRepos(t, root, []string{"repo", "gone"})
	planMustFail(t, root, root, "")
}

// A root that does not exist yet, as before the first sync, is skipped.
func TestForgePlanner_OrphanCleanupSkipsMissingRoot(t *testing.T) {
	root := filepath.Join(t.TempDir(), "missing")
	got := planDeletes(t, ForgePlannerConfig{TargetPath: root}, []string{"org/repo"}, root)
	if len(got) != 0 {
		t.Errorf("deletes = %v, want none", got)
	}
}

// planMustFail checks that Plan returns an error and no action at all.
func planMustFail(t *testing.T, target string, roots ...string) {
	t.Helper()
	planner := NewForgePlanner(&mockForgeProvider{
		name:     "gitea",
		orgRepos: []*provider.Repository{{Name: "repo", FullName: "org/repo"}},
	}, ForgePlannerConfig{TargetPath: target, Organization: "org"})

	plan, err := planner.Plan(context.Background(), PlanRequest{
		Options: PlanOptions{CleanupOrphans: true, Roots: roots},
	})
	if err == nil {
		t.Error("Plan() error = nil, want an error")
	}
	if len(plan.Actions) != 0 {
		t.Errorf("actions = %v, want none", plan.Actions)
	}
}

func mkSymlink(t *testing.T, to, name string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(to, name); err != nil {
		t.Skipf("symbolic links unavailable: %v", err)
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
