// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package repository

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/gizzahub/gzh-cli-gitforge/internal/testutil"
)

func TestBulkCleanDryRun(t *testing.T) {
	// Create a repo with an untracked file
	repoDir := testutil.TempGitRepoWithCommit(t)
	untrackedFile := filepath.Join(repoDir, "untracked.txt")
	if err := os.WriteFile(untrackedFile, []byte("temp"), 0o644); err != nil {
		t.Fatalf("failed to create untracked file: %v", err)
	}

	parentDir := filepath.Dir(repoDir)
	client := NewClient()

	result, err := client.BulkClean(context.Background(), BulkCleanOptions{
		Directory: parentDir,
		DryRun:    true,
		MaxDepth:  1,
	})
	if err != nil {
		t.Fatalf("BulkClean failed: %v", err)
	}

	if len(result.Repositories) == 0 {
		t.Fatal("expected at least one repository result")
	}

	found := false
	for _, repo := range result.Repositories {
		if repo.Path == repoDir {
			found = true
			if repo.Status != StatusWouldClean {
				t.Errorf("expected status %q, got %q", StatusWouldClean, repo.Status)
			}
			if repo.FilesCount != 1 {
				t.Errorf("expected 1 file, got %d", repo.FilesCount)
			}
			// File should still exist (dry-run)
			if _, err := os.Stat(untrackedFile); os.IsNotExist(err) {
				t.Error("file should not have been deleted in dry-run mode")
			}
		}
	}
	if !found {
		t.Errorf("repo %s not found in results", repoDir)
	}
}

func TestBulkCleanForce(t *testing.T) {
	repoDir := testutil.TempGitRepoWithCommit(t)
	untrackedFile := filepath.Join(repoDir, "untracked.txt")
	if err := os.WriteFile(untrackedFile, []byte("temp"), 0o644); err != nil {
		t.Fatalf("failed to create untracked file: %v", err)
	}

	parentDir := filepath.Dir(repoDir)
	client := NewClient()

	result, err := client.BulkClean(context.Background(), BulkCleanOptions{
		Directory: parentDir,
		DryRun:    false,
		MaxDepth:  1,
	})
	if err != nil {
		t.Fatalf("BulkClean failed: %v", err)
	}

	for _, repo := range result.Repositories {
		if repo.Path == repoDir {
			if repo.Status != StatusCleaned {
				t.Errorf("expected status %q, got %q", StatusCleaned, repo.Status)
			}
			if repo.FilesCount != 1 {
				t.Errorf("expected 1 file removed, got %d", repo.FilesCount)
			}
			// File should be deleted
			if _, err := os.Stat(untrackedFile); !os.IsNotExist(err) {
				t.Error("file should have been deleted in force mode")
			}
		}
	}
}

func TestBulkCleanNothingToClean(t *testing.T) {
	repoDir := testutil.TempGitRepoWithCommit(t)
	parentDir := filepath.Dir(repoDir)
	client := NewClient()

	result, err := client.BulkClean(context.Background(), BulkCleanOptions{
		Directory: parentDir,
		DryRun:    true,
		MaxDepth:  1,
	})
	if err != nil {
		t.Fatalf("BulkClean failed: %v", err)
	}

	for _, repo := range result.Repositories {
		if repo.Path == repoDir {
			if repo.Status != StatusNothingToClean {
				t.Errorf("expected status %q, got %q", StatusNothingToClean, repo.Status)
			}
			if repo.FilesCount != 0 {
				t.Errorf("expected 0 files, got %d", repo.FilesCount)
			}
		}
	}
}

func TestBulkCleanWithDirectories(t *testing.T) {
	repoDir := testutil.TempGitRepoWithCommit(t)

	// Create an untracked directory with a file
	untrackedDir := filepath.Join(repoDir, "tmpdir")
	if err := os.Mkdir(untrackedDir, 0o755); err != nil {
		t.Fatalf("failed to create directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(untrackedDir, "file.txt"), []byte("temp"), 0o644); err != nil {
		t.Fatalf("failed to create file: %v", err)
	}

	parentDir := filepath.Dir(repoDir)
	client := NewClient()

	// Without -d flag, directory should not be removed
	result, err := client.BulkClean(context.Background(), BulkCleanOptions{
		Directory:         parentDir,
		DryRun:            true,
		RemoveDirectories: false,
		MaxDepth:          1,
	})
	if err != nil {
		t.Fatalf("BulkClean failed: %v", err)
	}

	for _, repo := range result.Repositories {
		if repo.Path == repoDir {
			if repo.Status != StatusNothingToClean {
				t.Errorf("expected %q without -d flag, got %q", StatusNothingToClean, repo.Status)
			}
		}
	}

	// With -d flag, directory should be listed
	result, err = client.BulkClean(context.Background(), BulkCleanOptions{
		Directory:         parentDir,
		DryRun:            true,
		RemoveDirectories: true,
		MaxDepth:          1,
	})
	if err != nil {
		t.Fatalf("BulkClean failed: %v", err)
	}

	for _, repo := range result.Repositories {
		if repo.Path == repoDir {
			if repo.Status != StatusWouldClean {
				t.Errorf("expected %q with -d flag, got %q", StatusWouldClean, repo.Status)
			}
			if repo.FilesCount == 0 {
				t.Error("expected files to clean with -d flag")
			}
		}
	}
}

func TestBulkCleanWithIgnored(t *testing.T) {
	repoDir := testutil.TempGitRepoWithCommit(t)

	// Create .gitignore and an ignored file
	if err := os.WriteFile(filepath.Join(repoDir, ".gitignore"), []byte("*.log\n"), 0o644); err != nil {
		t.Fatalf("failed to create .gitignore: %v", err)
	}
	ctx := context.Background()
	cmd := exec.CommandContext(ctx, "git", "add", ".gitignore")
	cmd.Dir = repoDir
	_ = cmd.Run()
	cmd = exec.CommandContext(ctx, "git", "commit", "-m", "add gitignore")
	cmd.Dir = repoDir
	_ = cmd.Run()

	if err := os.WriteFile(filepath.Join(repoDir, "debug.log"), []byte("log"), 0o644); err != nil {
		t.Fatalf("failed to create ignored file: %v", err)
	}

	parentDir := filepath.Dir(repoDir)
	client := NewClient()

	// Without -x, ignored file should not be listed
	result, err := client.BulkClean(context.Background(), BulkCleanOptions{
		Directory: parentDir,
		DryRun:    true,
		MaxDepth:  1,
	})
	if err != nil {
		t.Fatalf("BulkClean failed: %v", err)
	}

	for _, repo := range result.Repositories {
		if repo.Path == repoDir {
			if repo.Status != StatusNothingToClean {
				t.Errorf("expected %q without -x, got %q", StatusNothingToClean, repo.Status)
			}
		}
	}

	// With OnlyIgnored (-X), ignored file should be listed
	result, err = client.BulkClean(context.Background(), BulkCleanOptions{
		Directory:   parentDir,
		DryRun:      true,
		OnlyIgnored: true,
		MaxDepth:    1,
	})
	if err != nil {
		t.Fatalf("BulkClean failed: %v", err)
	}

	for _, repo := range result.Repositories {
		if repo.Path == repoDir {
			if repo.Status != StatusWouldClean {
				t.Errorf("expected %q with -X flag, got %q", StatusWouldClean, repo.Status)
			}
		}
	}
}

func TestBulkCleanIncludeExcludeFilter(t *testing.T) {
	// Create two repos under a parent directory
	parentDir := t.TempDir()

	repo1 := filepath.Join(parentDir, "project-a")
	repo2 := filepath.Join(parentDir, "project-b")

	ctx := context.Background()
	for _, dir := range []string{repo1, repo2} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatalf("failed to create dir: %v", err)
		}
		cmd := exec.CommandContext(ctx, "git", "init")
		cmd.Dir = dir
		_ = cmd.Run()
		cmd = exec.CommandContext(ctx, "git", "config", "user.email", "test@test.com")
		cmd.Dir = dir
		_ = cmd.Run()
		cmd = exec.CommandContext(ctx, "git", "config", "user.name", "Test")
		cmd.Dir = dir
		_ = cmd.Run()
		if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Test"), 0o644); err != nil {
			t.Fatalf("failed to create file: %v", err)
		}
		cmd = exec.CommandContext(ctx, "git", "add", ".")
		cmd.Dir = dir
		_ = cmd.Run()
		cmd = exec.CommandContext(ctx, "git", "commit", "-m", "init")
		cmd.Dir = dir
		_ = cmd.Run()

		// Add untracked file
		if err := os.WriteFile(filepath.Join(dir, "untracked.txt"), []byte("temp"), 0o644); err != nil {
			t.Fatalf("failed to create untracked file: %v", err)
		}
	}

	client := NewClient()

	// Include only project-a
	result, err := client.BulkClean(context.Background(), BulkCleanOptions{
		Directory:      parentDir,
		DryRun:         true,
		IncludePattern: "project-a",
		MaxDepth:       1,
	})
	if err != nil {
		t.Fatalf("BulkClean failed: %v", err)
	}

	if result.TotalProcessed != 1 {
		t.Errorf("expected 1 processed repo (include filter), got %d", result.TotalProcessed)
	}

	// Exclude project-a
	result, err = client.BulkClean(context.Background(), BulkCleanOptions{
		Directory:      parentDir,
		DryRun:         true,
		ExcludePattern: "project-a",
		MaxDepth:       1,
	})
	if err != nil {
		t.Fatalf("BulkClean failed: %v", err)
	}

	if result.TotalProcessed != 1 {
		t.Errorf("expected 1 processed repo (exclude filter), got %d", result.TotalProcessed)
	}
}

func TestBulkCleanEmptyDirectory(t *testing.T) {
	emptyDir := t.TempDir()
	client := NewClient()

	result, err := client.BulkClean(context.Background(), BulkCleanOptions{
		Directory: emptyDir,
		DryRun:    true,
		MaxDepth:  1,
	})
	if err != nil {
		t.Fatalf("BulkClean failed: %v", err)
	}

	if result.TotalProcessed != 0 {
		t.Errorf("expected 0 processed repos, got %d", result.TotalProcessed)
	}
}

func TestParseCleanOutput(t *testing.T) {
	tests := []struct {
		name   string
		output string
		want   int
	}{
		{
			name:   "dry-run output",
			output: "Would remove untracked.txt\nWould remove tmp/\n",
			want:   2,
		},
		{
			name:   "force output",
			output: "Removing untracked.txt\nRemoving tmp/\n",
			want:   2,
		},
		{
			name:   "empty output",
			output: "",
			want:   0,
		},
		{
			name:   "whitespace only",
			output: "  \n  \n",
			want:   0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			files := parseCleanOutput(tt.output)
			if len(files) != tt.want {
				t.Errorf("parseCleanOutput() returned %d files, want %d", len(files), tt.want)
			}
		})
	}
}

// A yes covers what was on disk when the files were listed.
func TestBulkCleanConfirmedState(t *testing.T) {
	past := time.Now().Add(-time.Hour)
	for _, tt := range []struct {
		name   string
		opts   BulkCleanOptions
		change func(write func(name, content string)) // nil: nothing changes
	}{
		{"unchanged", BulkCleanOptions{RemoveDirectories: true}, nil},
		{"unchanged file only", BulkCleanOptions{}, nil},
		{"new content", BulkCleanOptions{RemoveDirectories: true}, func(write func(name, content string)) {
			write("out/late0", "y")
		}},
		{"new content of a file", BulkCleanOptions{}, func(write func(name, content string)) {
			write("top", "y")
		}},
		{"git file", BulkCleanOptions{RemoveDirectories: true}, func(write func(name, content string)) {
			write("out/.git", "x")
		}},
		{"broken git directory", BulkCleanOptions{RemoveDirectories: true}, func(write func(name, content string)) {
			write("out/clone/.git/objects/pack", "x")
		}},
		{"pattern with a space", BulkCleanOptions{RemoveDirectories: true, OnlyIgnored: true, ExcludePatterns: []string{"*.o", " late*"}}, func(write func(name, content string)) {
			write("out/late1", "x")
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			repoDir := testutil.TempGitRepoWithCommit(t)
			write := func(name, content string) {
				path := filepath.Join(repoDir, filepath.FromSlash(name))
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			names := []string{"top", "out/late0"}
			for _, name := range names {
				write(name, "x")
				if err := os.Chtimes(filepath.Join(repoDir, filepath.FromSlash(name)), past, past); err != nil {
					t.Fatal(err)
				}
			}
			opts := tt.opts
			opts.Directory, opts.DryRun = repoDir, true
			client := NewClient()
			preview, err := client.BulkClean(t.Context(), opts)
			if err != nil {
				t.Fatal(err)
			}
			want := StatusCleaned
			if tt.change != nil {
				want = StatusError
				tt.change(write)
			}
			opts.DryRun, opts.Confirmed = false, preview
			result, err := client.BulkClean(t.Context(), opts)
			if err != nil {
				t.Fatal(err)
			}
			// A new .git makes its directory a repository of its own.
			index := slices.IndexFunc(result.Repositories, func(r RepositoryCleanResult) bool {
				return r.RelativePath == "."
			})
			if index < 0 || result.Repositories[index].Status != want {
				t.Fatalf("repositories = %+v, want . with status %s", result.Repositories, want)
			}
			if tt.change == nil {
				return
			}
			for _, name := range names {
				if _, err := os.Stat(filepath.Join(repoDir, filepath.FromSlash(name))); err != nil {
					t.Errorf("file is gone without a valid confirmation: %v", err)
				}
			}
		})
	}
}

// Git quotes some names and prints others as they are, spaces included.
func TestBulkCleanConfirmedUnusualNames(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not allow these names")
	}
	repoDir := testutil.TempGitRepoWithCommit(t)
	names := []string{" both ", "caf\u00e9", "a\tb", "a\nb", `a"b`, `a\b`}
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(repoDir, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	client := NewClient()
	opts := BulkCleanOptions{Directory: repoDir, DryRun: true}
	preview, err := client.BulkClean(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	opts.DryRun, opts.Confirmed = false, preview
	result, err := client.BulkClean(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Repositories) != 1 || result.Repositories[0].FilesCount != len(names) {
		t.Errorf("repositories = %+v, want one with %d files removed", result.Repositories, len(names))
	}
}

// Only a confirmed deletion compares files, so only that one needs to read them.
func TestBulkCleanUnreadableDirectory(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a directory that this user cannot read")
	}
	repoDir := testutil.TempGitRepoWithCommit(t)
	file, locked := filepath.Join(repoDir, "top"), filepath.Join(repoDir, "locked")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(locked, 0o000); err != nil {
		t.Fatal(err)
	}
	client := NewClient()
	clean := func(dryRun bool, confirmed *BulkCleanResult) *BulkCleanResult {
		t.Helper()
		result, err := client.BulkClean(t.Context(), BulkCleanOptions{
			Directory: repoDir, RemoveDirectories: true, DryRun: dryRun, Confirmed: confirmed,
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Repositories) != 1 {
			t.Fatalf("repositories = %+v, want one", result.Repositories)
		}
		return result
	}
	preview := clean(true, nil)
	if got := preview.Repositories[0]; got.Status != StatusWouldClean || got.FilesCount != 2 {
		t.Errorf("dry run = %+v, want 2 files to remove", got)
	}
	if got := clean(false, preview).Repositories[0]; got.Status != StatusError {
		t.Errorf("confirmed deletion = %+v, want an error", got)
	}
	if _, err := os.Stat(file); err != nil {
		t.Errorf("file is gone although the files could not be compared: %v", err)
	}
	if got := clean(false, nil).Repositories[0]; got.Status != StatusCleaned || got.FilesCount != 2 {
		t.Errorf("deletion without a comparison = %+v, want 2 files removed", got)
	}
}

// With core.worktree git names files from the top of that work tree.
func TestBulkCleanConfirmedSeparateWorkTree(t *testing.T) {
	repoDir, workTree := testutil.TempGitRepoWithCommit(t), t.TempDir()
	for _, dir := range []string{repoDir, workTree} {
		if err := os.Mkdir(filepath.Join(dir, "out"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "out", "a"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := exec.CommandContext(t.Context(), "git", "-C", repoDir, "config", "core.worktree", workTree).CombinedOutput(); err != nil {
		t.Fatalf("git config: %v: %s", err, out)
	}
	client := NewClient()
	clean := func(dryRun bool, confirmed *BulkCleanResult) *BulkCleanResult {
		t.Helper()
		result, err := client.BulkClean(t.Context(), BulkCleanOptions{
			Directory: repoDir, RemoveDirectories: true, DryRun: dryRun, Confirmed: confirmed,
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Repositories) != 1 {
			t.Fatalf("repositories = %+v, want one", result.Repositories)
		}
		return result
	}
	preview := clean(true, nil)
	late := filepath.Join(workTree, "out", "late")
	if err := os.WriteFile(late, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := clean(false, preview).Repositories[0]; got.Status != StatusError {
		t.Errorf("deletion after a change = %+v, want an error", got)
	}
	if _, err := os.Stat(late); err != nil {
		t.Errorf("file is gone without a confirmation: %v", err)
	}
	if got := clean(false, clean(true, nil)).Repositories[0]; got.Status != StatusCleaned {
		t.Errorf("deletion of an unchanged tree = %+v, want it cleaned", got)
	}
}
