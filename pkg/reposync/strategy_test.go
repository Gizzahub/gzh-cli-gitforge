// Copyright (c) 2025 Gizzahub
// SPDX-License-Identifier: MIT

package reposync

import (
	"os"
	"path/filepath"
	"testing"

	repo "github.com/gizzahub/gzh-cli-gitforge/pkg/repository"
)

func TestParseStrategyReclone(t *testing.T) {
	for _, value := range []string{"reclone", "clone", "Reclone", "CLONE"} {
		got, err := ParseStrategy(value)
		if err != nil || got != StrategyReclone {
			t.Errorf("ParseStrategy(%q) = %q, %v, want %q", value, got, err, StrategyReclone)
		}
	}
}

func TestParseStrategyEmptyIsPull(t *testing.T) {
	if got, err := ParseStrategy(""); err != nil || got != StrategyPull {
		t.Errorf("ParseStrategy(\"\") = %q, %v, want %q", got, err, StrategyPull)
	}
}

// An action that names no strategy must not discard uncommitted changes.
func TestGitExecutorEmptyStrategyKeepsLocalWork(t *testing.T) {
	remote, target, _, _ := branchResolutionFixture(t)
	path := filepath.Join(target, "branch.txt")
	if err := os.WriteFile(path, []byte(localWork), 0o600); err != nil {
		t.Fatalf("edit tracked file: %v", err)
	}

	if _, err := (GitExecutor{}).runCloneOrUpdate(t.Context(), repo.NewClient(), nopGitLogger{}, Action{
		Type: ActionUpdate,
		Repo: RepoSpec{Name: "fixture", CloneURL: remote, TargetPath: target},
	}, RunOptions{}, NoopProgressSink{}); err != nil {
		t.Fatalf("runCloneOrUpdate() error = %v, want dirty skip", err)
	}
	assertLocalWorkKept(t, path)
}
