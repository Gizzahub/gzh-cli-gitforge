// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package history

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gizzahub/gzh-cli-gitforge/internal/gitcmd"
	"github.com/gizzahub/gzh-cli-gitforge/internal/testutil"
	"github.com/gizzahub/gzh-cli-gitforge/pkg/repository"
)

// These run real git because the defect was in how its exit code reached the
// callers; a mock that returns ExitCode 0 cannot show it.
func TestGitFailureIsReported(t *testing.T) {
	ctx := context.Background()
	repo := &repository.Repository{Path: testutil.TempGitRepoWithCommit(t)}
	executor := gitcmd.NewExecutor()

	tests := []struct {
		name string
		run  func() error
		want string
	}{
		{"blame of a missing file", func() error {
			_, err := NewFileHistoryTracker(executor).GetBlame(ctx, repo, "no-such-file")
			return err
		}, "no-such-file"},
		{"stats of a missing branch", func() error {
			_, err := NewHistoryAnalyzer(executor).Analyze(ctx, repo, AnalyzeOptions{Branch: "no-such-branch"})
			return err
		}, "no-such-branch"},
		{"trends of a missing branch", func() error {
			_, err := NewHistoryAnalyzer(executor).GetTrends(ctx, repo, TrendOptions{Branch: "no-such-branch"})
			return err
		}, "no-such-branch"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.run()
			if err == nil {
				t.Fatal("error = nil, want the git failure")
			}
			if errors.Is(err, ErrEmptyHistory) || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %v, want git's message naming %s", err, tt.want)
			}
		})
	}
}

// git log exits non-zero in a repository without commits. That is still an
// empty history, not a failed command.
func TestEmptyRepositoryIsEmptyHistory(t *testing.T) {
	ctx := context.Background()
	repo := &repository.Repository{Path: testutil.TempGitRepo(t)}
	executor := gitcmd.NewExecutor()

	if _, err := NewHistoryAnalyzer(executor).Analyze(ctx, repo, AnalyzeOptions{}); !errors.Is(err, ErrEmptyHistory) {
		t.Errorf("Analyze() error = %v, want ErrEmptyHistory", err)
	}
	if _, err := NewHistoryAnalyzer(executor).GetTrends(ctx, repo, TrendOptions{}); !errors.Is(err, ErrEmptyHistory) {
		t.Errorf("GetTrends() error = %v, want ErrEmptyHistory", err)
	}
	contributors, err := NewContributorAnalyzer(executor).Analyze(ctx, repo, ContributorOptions{})
	if err != nil || len(contributors) != 0 {
		t.Errorf("contributors = %v, %v, want none and no error", contributors, err)
	}
}

func TestContributorStatsFailureIsReported(t *testing.T) {
	executor := &mockExecutor{runFunc: func(_ context.Context, _ string, args ...string) (*gitcmd.Result, error) {
		if args[0] == "shortlog" {
			return &gitcmd.Result{Stdout: "     3\tA <a@example.com>\n"}, nil
		}
		return &gitcmd.Result{ExitCode: 128, Stderr: "fatal: bad object"}, nil
	}}

	_, err := NewContributorAnalyzer(executor).Analyze(context.Background(), &repository.Repository{Path: "/r"}, ContributorOptions{})
	if err == nil || !strings.Contains(err.Error(), "bad object") {
		t.Errorf("Analyze() error = %v, want the failed log reported", err)
	}
}

// The executor refuses "&" in an argument. That must neither fail the whole
// report nor leave the contributor with zeros.
func TestContributorEmailWithRefusedCharacter(t *testing.T) {
	// A backslash is not refused, but "\1" is an invalid back-reference.
	for _, email := range []string{"r&d@example.com", `CORP\1user`, `a\(b@example.com`} {
		t.Run(email, func(t *testing.T) { checkContributorLines(t, email) })
	}
}

func checkContributorLines(t *testing.T, email string) {
	t.Helper()
	ctx := context.Background()
	dir := testutil.TempGitRepoWithCommit(t)
	if err := os.WriteFile(filepath.Join(dir, "lab.txt"), []byte("one\ntwo\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"add", "lab.txt"},
		{"-c", "user.name=Lab", "-c", "user.email=" + email, "commit", "-m", "lab"},
	} {
		cmd := exec.CommandContext(ctx, "git", args...) // #nosec G204 -- test fixture with fixed git commands.
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	contributors, err := NewContributorAnalyzer(gitcmd.NewExecutor()).Analyze(
		ctx, &repository.Repository{Path: dir}, ContributorOptions{},
	)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range contributors {
		if c.Email == email {
			if c.LinesAdded != 2 {
				t.Errorf("lines added = %d, want 2", c.LinesAdded)
			}
			return
		}
	}
	t.Errorf("contributor %s is missing", email)
}
