// Package reposync provides repository synchronization orchestration.
package reposync

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/gizzahub/gzh-cli-gitforge/pkg/provider"
)

// mockForgeProvider is a test implementation of ForgeProvider.
type mockForgeProvider struct {
	name     string
	orgRepos []*provider.Repository
	orgErr   error
	usrRepos []*provider.Repository
	usrErr   error
}

func (m *mockForgeProvider) Name() string { return m.name }

func (m *mockForgeProvider) ListOrganizationRepos(_ context.Context, _ string) ([]*provider.Repository, error) {
	return m.orgRepos, m.orgErr
}

func (m *mockForgeProvider) ListUserRepos(_ context.Context, _ string) ([]*provider.Repository, error) {
	return m.usrRepos, m.usrErr
}

func TestNewForgePlanner(t *testing.T) {
	p := &mockForgeProvider{name: "github"}
	cfg := ForgePlannerConfig{
		TargetPath:   "/tmp/repos",
		Organization: "myorg",
	}

	planner := NewForgePlanner(p, cfg)

	if planner == nil {
		t.Fatal("NewForgePlanner returned nil")
	}
	if planner.provider != p {
		t.Error("provider not set correctly")
	}
	if planner.config.TargetPath != cfg.TargetPath {
		t.Error("config not set correctly")
	}
}

func TestForgePlanner_Plan(t *testing.T) {
	t.Run("returns empty plan when no repos", func(t *testing.T) {
		p := &mockForgeProvider{name: "github", orgRepos: []*provider.Repository{}}
		planner := NewForgePlanner(p, ForgePlannerConfig{
			TargetPath:   "/tmp/repos",
			Organization: "myorg",
		})

		plan, err := planner.Plan(context.Background(), PlanRequest{})
		if err != nil {
			t.Errorf("unexpected error: %v", err)
		}
		if len(plan.Actions) != 0 {
			t.Errorf("expected empty plan, got %d actions", len(plan.Actions))
		}
	})

	t.Run("creates clone actions for new repos", func(t *testing.T) {
		tmpDir := t.TempDir()
		repos := []*provider.Repository{
			{Name: "repo1", CloneURL: "https://github.com/org/repo1.git"},
			{Name: "repo2", CloneURL: "https://github.com/org/repo2.git"},
		}
		p := &mockForgeProvider{name: "github", orgRepos: repos}
		planner := NewForgePlanner(p, ForgePlannerConfig{
			TargetPath:     tmpDir,
			Organization:   "myorg",
			IncludePrivate: true,
		})

		plan, err := planner.Plan(context.Background(), PlanRequest{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(plan.Actions) != 2 {
			t.Fatalf("expected 2 actions, got %d", len(plan.Actions))
		}
		for i, action := range plan.Actions {
			if action.Type != ActionClone {
				t.Errorf("action[%d]: expected clone, got %s", i, action.Type)
			}
		}
	})

	t.Run("creates update actions for existing repos", func(t *testing.T) {
		tmpDir := t.TempDir()
		// Create existing repo with .git directory
		repoDir := filepath.Join(tmpDir, "existing-repo")
		gitDir := filepath.Join(repoDir, ".git")
		if err := os.MkdirAll(gitDir, 0o755); err != nil {
			t.Fatal(err)
		}

		repos := []*provider.Repository{
			{Name: "existing-repo", CloneURL: "https://github.com/org/existing-repo.git"},
		}
		p := &mockForgeProvider{name: "github", orgRepos: repos}
		planner := NewForgePlanner(p, ForgePlannerConfig{
			TargetPath:     tmpDir,
			Organization:   "myorg",
			IncludePrivate: true,
		})

		plan, err := planner.Plan(context.Background(), PlanRequest{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(plan.Actions) != 1 {
			t.Fatalf("expected 1 action, got %d", len(plan.Actions))
		}
		if plan.Actions[0].Type != ActionUpdate {
			t.Errorf("expected update, got %s", plan.Actions[0].Type)
		}
	})

	t.Run("uses user repos when IsUser is true", func(t *testing.T) {
		tmpDir := t.TempDir()
		userRepos := []*provider.Repository{
			{Name: "user-repo", CloneURL: "https://github.com/user/user-repo.git"},
		}
		p := &mockForgeProvider{name: "github", usrRepos: userRepos}
		planner := NewForgePlanner(p, ForgePlannerConfig{
			TargetPath:     tmpDir,
			Organization:   "username",
			IsUser:         true,
			IncludePrivate: true,
		})

		plan, err := planner.Plan(context.Background(), PlanRequest{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(plan.Actions) != 1 {
			t.Fatalf("expected 1 action, got %d", len(plan.Actions))
		}
		if plan.Actions[0].Repo.Name != "user-repo" {
			t.Errorf("expected user-repo, got %s", plan.Actions[0].Repo.Name)
		}
	})

	t.Run("uses default strategy when not specified", func(t *testing.T) {
		tmpDir := t.TempDir()
		repos := []*provider.Repository{
			{Name: "repo1", CloneURL: "https://github.com/org/repo1.git"},
		}
		p := &mockForgeProvider{name: "github", orgRepos: repos}
		planner := NewForgePlanner(p, ForgePlannerConfig{
			TargetPath:     tmpDir,
			Organization:   "myorg",
			IncludePrivate: true,
		})

		plan, err := planner.Plan(context.Background(), PlanRequest{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if plan.Actions[0].Strategy != StrategyPull {
			t.Errorf("expected pull strategy, got %s", plan.Actions[0].Strategy)
		}
	})

	t.Run("returns error when provider fails", func(t *testing.T) {
		p := &mockForgeProvider{
			name:   "github",
			orgErr: context.DeadlineExceeded,
		}
		planner := NewForgePlanner(p, ForgePlannerConfig{
			TargetPath:   "/tmp/repos",
			Organization: "myorg",
		})

		_, err := planner.Plan(context.Background(), PlanRequest{})

		if err == nil {
			t.Error("expected error, got nil")
		}
	})

	t.Run("cleanup orphans preserves repos excluded by name filter", func(t *testing.T) {
		tmpDir := t.TempDir()
		for _, repoName := range []string{"api-server", "web-client"} {
			gitDir := filepath.Join(tmpDir, repoName, ".git")
			if err := os.MkdirAll(gitDir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		orphanDir := filepath.Join(tmpDir, "orphan-repo", ".git")
		if err := os.MkdirAll(orphanDir, 0o755); err != nil {
			t.Fatal(err)
		}

		repos := []*provider.Repository{
			{Name: "api-server", CloneURL: "https://github.com/org/api-server.git"},
			{Name: "web-client", CloneURL: "https://github.com/org/web-client.git"},
		}
		p := &mockForgeProvider{name: "github", orgRepos: repos}
		planner := NewForgePlanner(p, ForgePlannerConfig{
			TargetPath:            tmpDir,
			Organization:          "myorg",
			FilterIncludePatterns: []string{"^api-"},
		})

		plan, err := planner.Plan(context.Background(), PlanRequest{
			Options: PlanOptions{
				CleanupOrphans: true,
				Roots:          []string{tmpDir},
			},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		deletes := make([]string, 0)
		for _, action := range plan.Actions {
			if action.Type == ActionDelete {
				deletes = append(deletes, action.Repo.Name)
			}
		}

		if len(deletes) != 1 || deletes[0] != "orphan-repo" {
			t.Fatalf("delete actions = %v, want [orphan-repo]", deletes)
		}
	})
}

func TestForgePlanner_filterRepos(t *testing.T) {
	tests := []struct {
		name     string
		repos    []*provider.Repository
		config   ForgePlannerConfig
		expected int
	}{
		{
			name: "filters archived repos by default",
			repos: []*provider.Repository{
				{Name: "active", Archived: false},
				{Name: "archived", Archived: true},
			},
			config:   ForgePlannerConfig{},
			expected: 1,
		},
		{
			name: "includes archived when configured",
			repos: []*provider.Repository{
				{Name: "active", Archived: false},
				{Name: "archived", Archived: true},
			},
			config:   ForgePlannerConfig{IncludeArchived: true},
			expected: 2,
		},
		{
			name: "filters forks by default",
			repos: []*provider.Repository{
				{Name: "original", Fork: false},
				{Name: "forked", Fork: true},
			},
			config:   ForgePlannerConfig{},
			expected: 1,
		},
		{
			name: "includes forks when configured",
			repos: []*provider.Repository{
				{Name: "original", Fork: false},
				{Name: "forked", Fork: true},
			},
			config:   ForgePlannerConfig{IncludeForks: true},
			expected: 2,
		},
		{
			name: "filters private repos by default",
			repos: []*provider.Repository{
				{Name: "public", Private: false},
				{Name: "private", Private: true},
			},
			config:   ForgePlannerConfig{},
			expected: 1,
		},
		{
			name: "includes private when configured",
			repos: []*provider.Repository{
				{Name: "public", Private: false},
				{Name: "private", Private: true},
			},
			config:   ForgePlannerConfig{IncludePrivate: true},
			expected: 2,
		},
		{
			name: "applies all filters together",
			repos: []*provider.Repository{
				{Name: "public-active", Private: false, Archived: false, Fork: false},
				{Name: "private", Private: true},
				{Name: "archived", Archived: true},
				{Name: "fork", Fork: true},
			},
			config:   ForgePlannerConfig{},
			expected: 1,
		},
		{
			name: "includes repos matching name pattern",
			repos: []*provider.Repository{
				{Name: "api-server"},
				{Name: "web-client"},
				{Name: "docs"},
			},
			config:   ForgePlannerConfig{FilterIncludePatterns: []string{"api|web"}},
			expected: 2,
		},
		{
			name: "includes repos matching full name pattern",
			repos: []*provider.Repository{
				{Name: "manager", FullName: "platform/services/manager"},
				{Name: "manager", FullName: "tools/other/manager"},
			},
			config:   ForgePlannerConfig{FilterIncludePatterns: []string{"^platform/services/"}},
			expected: 1,
		},
		{
			name: "excludes repos matching name pattern",
			repos: []*provider.Repository{
				{Name: "api-server"},
				{Name: "api-archive"},
				{Name: "web-client"},
			},
			config:   ForgePlannerConfig{FilterExcludePatterns: []string{"archive"}},
			expected: 2,
		},
		{
			name: "exclude wins over include",
			repos: []*provider.Repository{
				{Name: "api-server"},
				{Name: "api-archive"},
				{Name: "web-client"},
			},
			config: ForgePlannerConfig{
				FilterIncludePatterns: []string{"api|web"},
				FilterExcludePatterns: []string{"archive"},
			},
			expected: 2,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := &mockForgeProvider{name: "github"}
			planner := NewForgePlanner(p, tt.config)

			filtered, err := planner.filterRepos(tt.repos)
			if err != nil {
				t.Fatalf("filterRepos() unexpected error: %v", err)
			}

			if len(filtered) != tt.expected {
				t.Errorf("expected %d repos, got %d", tt.expected, len(filtered))
			}
		})
	}
}

func TestForgePlanner_filterRepos_InvalidPattern(t *testing.T) {
	p := &mockForgeProvider{name: "github"}
	planner := NewForgePlanner(p, ForgePlannerConfig{
		FilterIncludePatterns: []string{"["},
	})

	_, err := planner.filterRepos([]*provider.Repository{{Name: "repo"}})

	if err == nil {
		t.Fatal("expected invalid regex error, got nil")
	}
}

func TestForgePlanner_toRepoSpec(t *testing.T) {
	t.Run("uses HTTPS URL by default", func(t *testing.T) {
		p := &mockForgeProvider{name: "github"}
		planner := NewForgePlanner(p, ForgePlannerConfig{
			TargetPath: "/tmp/repos",
		})
		repo := &provider.Repository{
			Name:     "myrepo",
			CloneURL: "https://github.com/org/myrepo.git",
			SSHURL:   "git@github.com:org/myrepo.git",
		}

		spec, err := planner.toRepoSpec(repo)
		if err != nil {
			t.Fatal(err)
		}

		if spec.CloneURL != repo.CloneURL {
			t.Errorf("expected HTTPS URL %s, got %s", repo.CloneURL, spec.CloneURL)
		}
	})

	t.Run("uses SSH URL when configured", func(t *testing.T) {
		p := &mockForgeProvider{name: "github"}
		planner := NewForgePlanner(p, ForgePlannerConfig{
			TargetPath: "/tmp/repos",
			CloneProto: "ssh",
		})
		repo := &provider.Repository{
			Name:     "myrepo",
			CloneURL: "https://github.com/org/myrepo.git",
			SSHURL:   "git@github.com:org/myrepo.git",
		}

		spec, err := planner.toRepoSpec(repo)
		if err != nil {
			t.Fatal(err)
		}

		if spec.CloneURL != repo.SSHURL {
			t.Errorf("expected SSH URL %s, got %s", repo.SSHURL, spec.CloneURL)
		}
	})

	t.Run("falls back to HTTPS when SSH URL is empty", func(t *testing.T) {
		p := &mockForgeProvider{name: "github"}
		planner := NewForgePlanner(p, ForgePlannerConfig{
			TargetPath: "/tmp/repos",
			CloneProto: "ssh",
		})
		repo := &provider.Repository{
			Name:     "myrepo",
			CloneURL: "https://github.com/org/myrepo.git",
			SSHURL:   "",
		}

		spec, err := planner.toRepoSpec(repo)
		if err != nil {
			t.Fatal(err)
		}

		if spec.CloneURL != repo.CloneURL {
			t.Errorf("expected HTTPS fallback %s, got %s", repo.CloneURL, spec.CloneURL)
		}
	})

	t.Run("sets correct target path", func(t *testing.T) {
		p := &mockForgeProvider{name: "gitlab"}
		planner := NewForgePlanner(p, ForgePlannerConfig{
			TargetPath: "/home/user/repos",
		})
		repo := &provider.Repository{Name: "myproject"}

		spec, err := planner.toRepoSpec(repo)
		if err != nil {
			t.Fatal(err)
		}

		expected := filepath.FromSlash("/home/user/repos/myproject")
		if spec.TargetPath != expected {
			t.Errorf("expected target path %s, got %s", expected, spec.TargetPath)
		}
	})

	t.Run("sets provider name", func(t *testing.T) {
		p := &mockForgeProvider{name: "gitea"}
		planner := NewForgePlanner(p, ForgePlannerConfig{TargetPath: "/tmp"})
		repo := &provider.Repository{Name: "myrepo"}

		spec, err := planner.toRepoSpec(repo)
		if err != nil {
			t.Fatal(err)
		}

		if spec.Provider != "gitea" {
			t.Errorf("expected provider gitea, got %s", spec.Provider)
		}
	})

	t.Run("sets branch from config", func(t *testing.T) {
		p := &mockForgeProvider{name: "github"}
		planner := NewForgePlanner(p, ForgePlannerConfig{
			TargetPath: "/tmp/repos",
			Branch:     "develop,master",
		})
		repo := &provider.Repository{Name: "myrepo"}

		spec, err := planner.toRepoSpec(repo)
		if err != nil {
			t.Fatal(err)
		}

		if spec.Branch != "develop,master" {
			t.Errorf("expected branch 'develop,master', got '%s'", spec.Branch)
		}
	})

	t.Run("branch empty when not configured", func(t *testing.T) {
		p := &mockForgeProvider{name: "github"}
		planner := NewForgePlanner(p, ForgePlannerConfig{
			TargetPath: "/tmp/repos",
		})
		repo := &provider.Repository{Name: "myrepo"}

		spec, err := planner.toRepoSpec(repo)
		if err != nil {
			t.Fatal(err)
		}

		if spec.Branch != "" {
			t.Errorf("expected empty branch, got '%s'", spec.Branch)
		}
	})
}

func TestForgePlanner_planOrphanCleanup(t *testing.T) {
	t.Run("identifies orphan directories", func(t *testing.T) {
		tmpDir := t.TempDir()

		// Create expected repo
		expectedRepo := filepath.Join(tmpDir, "expected-repo", ".git")
		if err := os.MkdirAll(expectedRepo, 0o755); err != nil {
			t.Fatal(err)
		}

		// Create orphan repo
		orphanRepo := filepath.Join(tmpDir, "orphan-repo", ".git")
		if err := os.MkdirAll(orphanRepo, 0o755); err != nil {
			t.Fatal(err)
		}

		repos := []*provider.Repository{{Name: "expected-repo"}}
		p := &mockForgeProvider{name: "github"}
		planner := NewForgePlanner(p, ForgePlannerConfig{TargetPath: tmpDir})

		orphans, err := planner.planOrphanCleanup(repos, []string{tmpDir})
		if err != nil {
			t.Fatal(err)
		}

		if len(orphans.Actions) != 1 {
			t.Fatalf("expected 1 orphan action, got %d", len(orphans.Actions))
		}
		if orphans.Actions[0].Type != ActionDelete {
			t.Errorf("expected delete action, got %s", orphans.Actions[0].Type)
		}
		if orphans.Actions[0].Repo.Name != "orphan-repo" {
			t.Errorf("expected orphan-repo, got %s", orphans.Actions[0].Repo.Name)
		}
	})

	t.Run("keeps and reports a directory without .git", func(t *testing.T) {
		tmpDir := t.TempDir()

		leftoverDir := filepath.Join(tmpDir, "leftover-repo")
		if err := os.MkdirAll(leftoverDir, 0o755); err != nil {
			t.Fatal(err)
		}
		// Add a file so it's not empty
		if err := os.WriteFile(filepath.Join(leftoverDir, "Dockerfile"), []byte("FROM alpine"), 0o644); err != nil {
			t.Fatal(err)
		}

		p := &mockForgeProvider{name: "github"}
		planner := NewForgePlanner(p, ForgePlannerConfig{TargetPath: tmpDir})

		orphans, err := planner.planOrphanCleanup([]*provider.Repository{}, []string{tmpDir})
		if err != nil {
			t.Fatal(err)
		}

		if len(orphans.Actions) != 0 {
			t.Fatalf("expected no action for a directory without .git, got %+v", orphans.Actions)
		}
		want := []KeptDirectory{{Path: leftoverDir, Reason: "not a git repository"}}
		if !slices.Equal(orphans.Kept, want) {
			t.Errorf("kept = %+v, want %+v", orphans.Kept, want)
		}
	})

	t.Run("orphan with .git uses correct reason", func(t *testing.T) {
		tmpDir := t.TempDir()

		// Create orphan with .git
		orphanDir := filepath.Join(tmpDir, "orphan-with-git", ".git")
		if err := os.MkdirAll(orphanDir, 0o755); err != nil {
			t.Fatal(err)
		}

		p := &mockForgeProvider{name: "github"}
		planner := NewForgePlanner(p, ForgePlannerConfig{TargetPath: tmpDir})

		orphans, err := planner.planOrphanCleanup([]*provider.Repository{}, []string{tmpDir})
		if err != nil {
			t.Fatal(err)
		}

		if len(orphans.Actions) != 1 {
			t.Fatalf("expected 1 action, got %d", len(orphans.Actions))
		}
		if orphans.Actions[0].Reason != "orphan: not in organization repository list" {
			t.Errorf("expected standard orphan reason, got %q", orphans.Actions[0].Reason)
		}
	})

	t.Run("skips dot directories", func(t *testing.T) {
		tmpDir := t.TempDir()

		// Create hidden directory with git
		hiddenDir := filepath.Join(tmpDir, ".hidden-repo", ".git")
		if err := os.MkdirAll(hiddenDir, 0o755); err != nil {
			t.Fatal(err)
		}

		p := &mockForgeProvider{name: "github"}
		planner := NewForgePlanner(p, ForgePlannerConfig{TargetPath: tmpDir})

		orphans, err := planner.planOrphanCleanup([]*provider.Repository{}, []string{tmpDir})
		if err != nil {
			t.Fatal(err)
		}

		if len(orphans.Actions) != 0 {
			t.Errorf("expected 0 actions for hidden dir, got %d", len(orphans.Actions))
		}
	})
}

func TestForgePlanner_Describe(t *testing.T) {
	t.Run("describes organization plan", func(t *testing.T) {
		p := &mockForgeProvider{name: "github"}
		planner := NewForgePlanner(p, ForgePlannerConfig{
			TargetPath:   "/tmp/repos",
			Organization: "myorg",
		})

		desc := planner.Describe(PlanRequest{})

		if desc == "" {
			t.Error("expected non-empty description")
		}
		if !contains(desc, "github") {
			t.Error("description should mention provider")
		}
		if !contains(desc, "organization") {
			t.Error("description should mention organization")
		}
		if !contains(desc, "myorg") {
			t.Error("description should mention org name")
		}
	})

	t.Run("describes user plan", func(t *testing.T) {
		p := &mockForgeProvider{name: "gitlab"}
		planner := NewForgePlanner(p, ForgePlannerConfig{
			TargetPath:   "/tmp/repos",
			Organization: "username",
			IsUser:       true,
		})

		desc := planner.Describe(PlanRequest{})

		if !contains(desc, "user") {
			t.Error("description should mention user")
		}
	})

	t.Run("includes custom strategy", func(t *testing.T) {
		p := &mockForgeProvider{name: "github"}
		planner := NewForgePlanner(p, ForgePlannerConfig{
			TargetPath:   "/tmp/repos",
			Organization: "myorg",
		})

		desc := planner.Describe(PlanRequest{
			Options: PlanOptions{DefaultStrategy: StrategyPull},
		})

		if !contains(desc, "pull") {
			t.Error("description should mention custom strategy")
		}
	})
}

func TestForgePlanner_buildTargetPath(t *testing.T) {
	tests := []struct {
		name     string
		config   ForgePlannerConfig
		repo     *provider.Repository
		expected string
	}{
		{
			name: "simple repo without subgroups",
			config: ForgePlannerConfig{
				TargetPath:   "/tmp/repos",
				Organization: "notes",
			},
			repo: &provider.Repository{
				Name:     "my-repo",
				FullName: "notes/my-repo",
			},
			expected: "/tmp/repos/my-repo",
		},
		{
			name: "nested mode without subgroups",
			config: ForgePlannerConfig{
				TargetPath:       "/tmp/repos",
				Organization:     "notes",
				IncludeSubgroups: true,
				SubgroupMode:     "nested",
			},
			repo: &provider.Repository{
				Name:     "my-repo",
				FullName: "notes/my-repo",
			},
			expected: "/tmp/repos/my-repo",
		},
		{
			name: "nested mode with one-level subgroup",
			config: ForgePlannerConfig{
				TargetPath:       "/tmp/repos",
				Organization:     "notes",
				IncludeSubgroups: true,
				SubgroupMode:     "nested",
			},
			repo: &provider.Repository{
				Name:     "my-repo",
				FullName: "notes/subgroup/my-repo",
			},
			expected: "/tmp/repos/subgroup/my-repo",
		},
		{
			name: "nested mode with multi-level subgroups",
			config: ForgePlannerConfig{
				TargetPath:       "/tmp/repos",
				Organization:     "notes",
				IncludeSubgroups: true,
				SubgroupMode:     "nested",
			},
			repo: &provider.Repository{
				Name:     "my-repo",
				FullName: "notes/parent/child/my-repo",
			},
			expected: "/tmp/repos/parent/child/my-repo",
		},
		{
			name: "flat mode without subgroups",
			config: ForgePlannerConfig{
				TargetPath:       "/tmp/repos",
				Organization:     "notes",
				IncludeSubgroups: true,
				SubgroupMode:     "flat",
			},
			repo: &provider.Repository{
				Name:     "my-repo",
				FullName: "notes/my-repo",
			},
			expected: "/tmp/repos/my-repo",
		},
		{
			name: "flat mode with subgroups",
			config: ForgePlannerConfig{
				TargetPath:       "/tmp/repos",
				Organization:     "notes",
				IncludeSubgroups: true,
				SubgroupMode:     "flat",
			},
			repo: &provider.Repository{
				Name:     "my-repo",
				FullName: "notes/subgroup/my-repo",
			},
			expected: "/tmp/repos/subgroup-my-repo",
		},
		{
			name: "flat mode with multi-level subgroups",
			config: ForgePlannerConfig{
				TargetPath:       "/tmp/repos",
				Organization:     "notes",
				IncludeSubgroups: true,
				SubgroupMode:     "flat",
			},
			repo: &provider.Repository{
				Name:     "my-repo",
				FullName: "notes/parent/child/my-repo",
			},
			expected: "/tmp/repos/parent-child-my-repo",
		},
		{
			name: "flat mode with custom separator (underscore)",
			config: ForgePlannerConfig{
				TargetPath:       "/tmp/repos",
				Organization:     "notes",
				IncludeSubgroups: true,
				SubgroupMode:     "flat",
				FlatSeparator:    "_",
			},
			repo: &provider.Repository{
				Name:     "my-repo",
				FullName: "notes/parent/child/my-repo",
			},
			expected: "/tmp/repos/parent_child_my-repo",
		},
		{
			name: "flat mode with custom separator (dot)",
			config: ForgePlannerConfig{
				TargetPath:       "/tmp/repos",
				Organization:     "notes",
				IncludeSubgroups: true,
				SubgroupMode:     "flat",
				FlatSeparator:    ".",
			},
			repo: &provider.Repository{
				Name:     "my-repo",
				FullName: "notes/subgroup/my-repo",
			},
			expected: "/tmp/repos/subgroup.my-repo",
		},
		{
			name: "flat mode with empty separator (no separator)",
			config: ForgePlannerConfig{
				TargetPath:       "/tmp/repos",
				Organization:     "notes",
				IncludeSubgroups: true,
				SubgroupMode:     "flat",
				FlatSeparator:    "",
			},
			repo: &provider.Repository{
				Name:     "my-repo",
				FullName: "notes/parent/child/my-repo",
			},
			expected: "/tmp/repos/parent-child-my-repo", // empty string defaults to "-"
		},
		{
			name: "flat mode with devbox org (user's exact scenario)",
			config: ForgePlannerConfig{
				TargetPath:       "~/mydevbox",
				Organization:     "devbox",
				IncludeSubgroups: true,
				SubgroupMode:     "flat",
				FlatSeparator:    "",
			},
			repo: &provider.Repository{
				Name:     "agent-mesh-devbox",
				FullName: "devbox/agent-mesh-devbox",
			},
			expected: "~/mydevbox/agent-mesh-devbox", // should NOT have devbox- prefix
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := &mockForgeProvider{name: "gitlab"}
			planner := NewForgePlanner(p, tt.config)

			result, err := planner.buildTargetPath(tt.repo)
			if err != nil {
				t.Fatal(err)
			}

			if result != tt.expected {
				t.Errorf("buildTargetPath() = %s, want %s", result, tt.expected)
			}
		})
	}
}

func TestForgePlanner_stripOrgPrefix(t *testing.T) {
	tests := []struct {
		name     string
		org      string
		fullName string
		expected string
	}{
		{
			name:     "strips matching organization",
			org:      "notes",
			fullName: "notes/my-repo",
			expected: "my-repo",
		},
		{
			name:     "strips organization with subgroup",
			org:      "notes",
			fullName: "notes/subgroup/my-repo",
			expected: "subgroup/my-repo",
		},
		{
			name:     "strips organization with multi-level subgroups",
			org:      "notes",
			fullName: "notes/parent/child/my-repo",
			expected: "parent/child/my-repo",
		},
		{
			name:     "strips first component if org doesn't match",
			org:      "notes",
			fullName: "other-org/my-repo",
			expected: "my-repo",
		},
		{
			name:     "returns as-is if no slash",
			org:      "notes",
			fullName: "my-repo",
			expected: "my-repo",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := &mockForgeProvider{name: "gitlab"}
			planner := NewForgePlanner(p, ForgePlannerConfig{
				Organization: tt.org,
			})

			result := planner.stripOrgPrefix(tt.fullName)

			if result != tt.expected {
				t.Errorf("stripOrgPrefix() = %s, want %s", result, tt.expected)
			}
		})
	}
}

func TestForgePlanner_isValidFlatSeparator(t *testing.T) {
	tests := []struct {
		name      string
		separator string
		expected  bool
	}{
		{"valid dash", "-", true},
		{"valid underscore", "_", true},
		{"valid dot", ".", true},
		{"valid space", " ", true},
		{"valid empty", "", true},
		{"invalid slash", "/", false},
		{"invalid backslash", "\\", false},
		{"invalid colon", ":", false},
		{"invalid asterisk", "*", false},
		{"invalid question", "?", false},
		{"invalid quote", "\"", false},
		{"invalid less than", "<", false},
		{"invalid greater than", ">", false},
		{"invalid pipe", "|", false},
		{"valid multi-char", "--", true},
		{"invalid with slash", "-/-", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := isValidFlatSeparator(tt.separator)
			if result != tt.expected {
				t.Errorf("isValidFlatSeparator(%q) = %v, want %v", tt.separator, result, tt.expected)
			}
		})
	}
}

func TestNewForgePlanner_InvalidSeparator(t *testing.T) {
	t.Run("falls back to default separator when invalid", func(t *testing.T) {
		p := &mockForgeProvider{name: "gitlab"}
		config := ForgePlannerConfig{
			TargetPath:       "/tmp/repos",
			Organization:     "notes",
			IncludeSubgroups: true,
			SubgroupMode:     "flat",
			FlatSeparator:    "/", // invalid separator
		}

		planner := NewForgePlanner(p, config)

		// Should fall back to "-"
		if planner.config.FlatSeparator != "-" {
			t.Errorf("expected fallback to '-', got %q", planner.config.FlatSeparator)
		}
	})

	t.Run("preserves valid separator", func(t *testing.T) {
		p := &mockForgeProvider{name: "gitlab"}
		config := ForgePlannerConfig{
			SubgroupMode:  "flat",
			FlatSeparator: "_",
		}

		planner := NewForgePlanner(p, config)

		if planner.config.FlatSeparator != "_" {
			t.Errorf("expected '_', got %q", planner.config.FlatSeparator)
		}
	})
}

func contains(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || s != "" && containsHelper(s, substr))
}

func containsHelper(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}
