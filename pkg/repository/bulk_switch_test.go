// Copyright (c) 2025 Gizzahub
// SPDX-License-Identifier: MIT

package repository

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func switchGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func switchWrite(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// switchRepo creates a repository on master that also has develop.
func switchRepo(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "repo")
	if err := os.Mkdir(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	switchGit(t, dir, "init", "-q", "-b", "master")
	switchWrite(t, dir, "a.txt", "a\n")
	switchGit(t, dir, "add", ".")
	switchGit(t, dir, "commit", "-qm", "init")
	switchGit(t, dir, "branch", "develop")
	return dir
}

func toDevelop(context.Context, string) (string, error) { return "develop", nil }

// TestBulkSwitchPrimary checks every outcome twice: the preview must report the
// status the real run ends with, and must not move the repository.
func TestBulkSwitchPrimary(t *testing.T) {
	tests := []struct {
		name    string
		setup   func(t *testing.T, dir string)
		resolve func(context.Context, string) (string, error)
		want    string
		preview string // defaults to want
		branch  string // branch after the real run
		message string
	}{
		{name: "local branch", want: StatusSwitched, preview: StatusWouldSwitch, branch: "develop"},
		{
			name: "branch only on origin",
			setup: func(t *testing.T, dir string) {
				t.Helper()
				remote := filepath.Join(t.TempDir(), "origin.git")
				switchGit(t, dir, "clone", "-q", "--bare", dir, remote)
				switchGit(t, dir, "remote", "add", "origin", remote)
				switchGit(t, dir, "fetch", "-q", "origin")
				switchGit(t, dir, "branch", "-D", "develop")
			},
			want: StatusSwitched, preview: StatusWouldSwitch, branch: "develop",
		},
		{
			name:  "already on the declared branch",
			setup: func(t *testing.T, dir string) { t.Helper(); switchGit(t, dir, "checkout", "-q", "develop") },
			want:  StatusAlreadyOnBranch, branch: "develop",
		},
		{
			name:    "no declaration",
			resolve: func(context.Context, string) (string, error) { return "", nil },
			want:    StatusNoDeclaredBranch, branch: "master",
		},
		{
			name:  "task branch",
			setup: func(t *testing.T, dir string) { t.Helper(); switchGit(t, dir, "checkout", "-qb", "feat/x") },
			want:  StatusOtherBranch, branch: "feat/x", message: "feat/x",
		},
		{
			name:    "task branch with an unresolvable declaration",
			setup:   func(t *testing.T, dir string) { t.Helper(); switchGit(t, dir, "checkout", "-qb", "feat/x") },
			resolve: func(context.Context, string) (string, error) { return "", errors.New("no ref") },
			want:    StatusOtherBranch, branch: "feat/x",
		},
		{
			name:  "detached HEAD",
			setup: func(t *testing.T, dir string) { t.Helper(); switchGit(t, dir, "checkout", "-q", "--detach") },
			want:  StatusOtherBranch, branch: "", message: "Detached HEAD",
		},
		{
			name:  "modified file",
			setup: func(t *testing.T, dir string) { t.Helper(); switchWrite(t, dir, "a.txt", "changed\n") },
			want:  StatusDirty, branch: "master",
		},
		{
			name:  "untracked file",
			setup: func(t *testing.T, dir string) { t.Helper(); switchWrite(t, dir, "new.txt", "new\n") },
			want:  StatusDirty, branch: "master",
		},
		{
			name: "merge in progress",
			setup: func(t *testing.T, dir string) {
				t.Helper()
				switchGit(t, dir, "checkout", "-qb", "side")
				switchWrite(t, dir, "b.txt", "b\n")
				switchGit(t, dir, "add", ".")
				switchGit(t, dir, "commit", "-qm", "side")
				switchGit(t, dir, "checkout", "-q", "master")
				switchGit(t, dir, "merge", "-q", "--no-ff", "--no-commit", "-s", "ours", "side")
			},
			want: StatusMergeInProgress, branch: "master",
		},
		{
			name: "cherry-pick sequence with a clean tree",
			setup: func(t *testing.T, dir string) {
				t.Helper()
				switchGit(t, dir, "checkout", "-qb", "side")
				for _, content := range []string{"side 1\n", "side 2\n"} {
					switchWrite(t, dir, "a.txt", content)
					switchGit(t, dir, "commit", "-qam", content)
				}
				switchGit(t, dir, "checkout", "-q", "master")
				switchWrite(t, dir, "a.txt", "master\n")
				switchGit(t, dir, "commit", "-qam", "master")
				if err := exec.CommandContext(t.Context(), "git", "-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com",
					"cherry-pick", "side~2..side").Run(); err == nil {
					t.Fatal("cherry-pick did not stop on the conflict")
				}
				switchWrite(t, dir, "a.txt", "resolved\n")
				switchGit(t, dir, "commit", "-qam", "resolved")
			},
			want: StatusOperationInProgress, branch: "master", message: "cherry-pick",
		},
		{
			name: "bisect that is still on its branch",
			setup: func(t *testing.T, dir string) {
				t.Helper()
				// The file bisect leaves, not `git bisect`: that is a separate
				// program, which the Git 2.30 build in CI does not have.
				switchWrite(t, dir, ".git/BISECT_START", "master\n")
			},
			want: StatusOperationInProgress, branch: "master", message: "bisect",
		},
		{
			name: "declared branch being rebased in another worktree",
			setup: func(t *testing.T, dir string) {
				t.Helper()
				wt := filepath.Join(t.TempDir(), "wt")
				switchGit(t, dir, "worktree", "add", "-q", wt, "develop")
				switchWrite(t, wt, "a.txt", "develop\n")
				switchGit(t, wt, "commit", "-qam", "develop")
				switchWrite(t, dir, "a.txt", "master\n")
				switchGit(t, dir, "commit", "-qam", "master")
				if err := exec.CommandContext(t.Context(), "git", "-C", wt, "-c", "user.name=t", "-c", "user.email=t@example.com",
					"rebase", "master").Run(); err == nil {
					t.Fatal("rebase did not stop on the conflict")
				}
			},
			want: StatusBranchInUse, branch: "master",
		},
		{
			name: "declared branch in another worktree",
			setup: func(t *testing.T, dir string) {
				t.Helper()
				switchGit(t, dir, "worktree", "add", "-q", filepath.Join(t.TempDir(), "wt"), "develop")
			},
			want: StatusBranchInUse, branch: "master", message: "is in use by worktree",
		},
		{
			name: "declared branch in a worktree whose directory is gone",
			setup: func(t *testing.T, dir string) {
				t.Helper()
				wt := filepath.Join(t.TempDir(), "wt")
				switchGit(t, dir, "worktree", "add", "-q", wt, "develop")
				if err := os.RemoveAll(wt); err != nil {
					t.Fatal(err)
				}
			},
			want: StatusBranchInUse, branch: "master",
		},
		{
			name:    "declared branch without a ref",
			resolve: func(context.Context, string) (string, error) { return "", errors.New("no local or remote ref") },
			want:    StatusError, branch: "master", message: "no local or remote ref",
		},
		{
			name:    "declared name that git reads as an option",
			resolve: func(context.Context, string) (string, error) { return "--detach", nil },
			want:    StatusError, branch: "master",
		},
		{
			name:    "branch resolved but absent locally and on origin",
			resolve: func(context.Context, string) (string, error) { return "trunk", nil },
			want:    StatusError, branch: "master", message: "locally or on origin",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := switchRepo(t)
			if tt.setup != nil {
				tt.setup(t, dir)
			}
			opts := BulkSwitchOptions{Directory: dir, ResolveBranch: toDevelop, FromBranches: []string{"master", "main"}}
			if tt.resolve != nil {
				opts.ResolveBranch = tt.resolve
			}
			before := switchGit(t, dir, "branch", "--show-current")

			opts.DryRun = true
			got := runSwitchOne(t, opts)
			want := tt.preview
			if want == "" {
				want = tt.want
			}
			if got.Status != want {
				t.Errorf("dry-run status = %q (%s), want %q", got.Status, got.Message, want)
			}
			if after := switchGit(t, dir, "branch", "--show-current"); after != before {
				t.Fatalf("dry-run moved the repository from %q to %q", before, after)
			}

			opts.DryRun = false
			got = runSwitchOne(t, opts)
			if got.Status != tt.want {
				t.Errorf("status = %q (%s), want %q", got.Status, got.Message, tt.want)
			}
			if !strings.Contains(got.Message, tt.message) {
				t.Errorf("message = %q, want it to contain %q", got.Message, tt.message)
			}
			if after := switchGit(t, dir, "branch", "--show-current"); after != tt.branch {
				t.Errorf("branch = %q, want %q", after, tt.branch)
			}
		})
	}
}

func runSwitchOne(t *testing.T, opts BulkSwitchOptions) RepositorySwitchResult {
	t.Helper()
	result, err := NewClient().BulkSwitch(context.Background(), opts)
	if err != nil {
		t.Fatalf("BulkSwitch: %v", err)
	}
	if len(result.Repositories) != 1 {
		t.Fatalf("processed %d repositories, want 1", len(result.Repositories))
	}
	return result.Repositories[0]
}

func TestBulkSwitchPrimaryKeepsIgnoredFile(t *testing.T) {
	dir := switchRepo(t)
	switchGit(t, dir, "checkout", "-q", "develop")
	switchWrite(t, dir, "local.env", "from develop\n")
	switchGit(t, dir, "add", ".")
	switchGit(t, dir, "commit", "-qm", "track local.env")
	switchGit(t, dir, "checkout", "-q", "master")
	switchWrite(t, dir, ".gitignore", "local.env\n")
	switchGit(t, dir, "add", ".")
	switchGit(t, dir, "commit", "-qm", "ignore local.env")
	switchWrite(t, dir, "local.env", "mine\n")

	got := runSwitchOne(t, BulkSwitchOptions{Directory: dir, ResolveBranch: toDevelop, FromBranches: []string{"master"}})
	if got.Status != StatusError || !strings.Contains(got.Message, "local.env") {
		t.Errorf("status = %q, message = %q, want an error naming local.env", got.Status, got.Message)
	}
	content, err := os.ReadFile(filepath.Join(dir, "local.env")) // #nosec G304 -- test fixture path.
	if err != nil || string(content) != "mine\n" {
		t.Errorf("local.env = %q, %v; the ignored file must survive", content, err)
	}
}

func TestBulkSwitchPrimarySkipsLinkedWorktree(t *testing.T) {
	dir := switchRepo(t)
	switchGit(t, dir, "checkout", "-qb", "feat/x")
	wt := filepath.Join(t.TempDir(), "wt")
	switchGit(t, dir, "worktree", "add", "-q", wt, "master")

	got := runSwitchOne(t, BulkSwitchOptions{Directory: wt, ResolveBranch: toDevelop, FromBranches: []string{"master"}})
	if got.Status != StatusLinkedWorktree {
		t.Errorf("status = %q (%s), want %q", got.Status, got.Message, StatusLinkedWorktree)
	}
	if after := switchGit(t, wt, "branch", "--show-current"); after != "master" {
		t.Errorf("linked worktree moved to %q", after)
	}
}

func TestBulkSwitchPrimaryResolvesPerRepository(t *testing.T) {
	root := t.TempDir()
	targets := map[string]string{"one": "develop", "two": "next"}
	for name, branch := range targets {
		dir := filepath.Join(root, name)
		if err := os.Mkdir(dir, 0o750); err != nil {
			t.Fatal(err)
		}
		switchGit(t, dir, "init", "-q", "-b", "master")
		switchGit(t, dir, "commit", "-q", "--allow-empty", "-m", "init")
		switchGit(t, dir, "branch", branch)
	}
	result, err := NewClient().BulkSwitch(context.Background(), BulkSwitchOptions{
		Directory: root, FromBranches: []string{"master"},
		ResolveBranch: func(_ context.Context, path string) (string, error) { return targets[filepath.Base(path)], nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.TargetBranch != "" || result.Summary[StatusSwitched] != 2 {
		t.Errorf("TargetBranch = %q, Summary = %v", result.TargetBranch, result.Summary)
	}
	for _, repo := range result.Repositories {
		if want := targets[filepath.Base(repo.Path)]; repo.TargetBranch != want || repo.CurrentBranch != want {
			t.Errorf("%s: target %q, current %q, want %q", repo.Path, repo.TargetBranch, repo.CurrentBranch, want)
		}
	}
}

func TestBulkSwitchPrimaryRejectsUnsafeOptions(t *testing.T) {
	from := []string{"master"}
	for name, opts := range map[string]BulkSwitchOptions{
		"no target":              {},
		"no from":                {ResolveBranch: toDevelop},
		"branch and resolver":    {ResolveBranch: toDevelop, FromBranches: from, Branch: "develop"},
		"create":                 {ResolveBranch: toDevelop, FromBranches: from, Create: true},
		"force":                  {ResolveBranch: toDevelop, FromBranches: from, Force: true},
		"from without resolver":  {Branch: "develop", FromBranches: from},
		"option as branch value": {Branch: "--detach"},
	} {
		t.Run(name, func(t *testing.T) {
			opts.Directory = t.TempDir()
			if _, err := NewClient().BulkSwitch(context.Background(), opts); err == nil {
				t.Error("BulkSwitch accepted the options")
			}
		})
	}
}
