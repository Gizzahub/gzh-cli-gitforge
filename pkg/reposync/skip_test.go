// Copyright (c) 2025 Gizzahub
// SPDX-License-Identifier: MIT

package reposync

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	repo "github.com/gizzahub/gzh-cli-gitforge/pkg/repository"
)

func skipAction(kind ActionType, remote, target string) Action {
	return Action{
		Type: kind, Strategy: StrategySkip,
		Repo: RepoSpec{
			Name: "fixture", CloneURL: remote, TargetPath: target, Branch: "develop",
			AdditionalRemotes: map[string]string{"mirror": remote},
		},
	}
}

func TestParseStrategySkip(t *testing.T) {
	for _, value := range []string{"skip", "SKIP"} {
		if got, err := ParseStrategy(value); err != nil || got != StrategySkip {
			t.Errorf("ParseStrategy(%q) = %q, %v, want %q", value, got, err, StrategySkip)
		}
	}
}

func TestGitExecutorSkipLeavesRepositoryUnchanged(t *testing.T) {
	for _, kind := range []ActionType{ActionClone, ActionUpdate} {
		for _, dryRun := range []bool{false, true} {
			remote, target, _, _ := branchResolutionFixture(t)
			edited := filepath.Join(target, "branch.txt")
			if err := os.WriteFile(edited, []byte(localWork), 0o600); err != nil {
				t.Fatalf("edit tracked file: %v", err)
			}
			state := func() string {
				return gitFixture(t, target, "symbolic-ref", "HEAD") +
					gitFixture(t, target, "for-each-ref") + gitFixture(t, target, "remote", "-v")
			}
			before := state()

			result, err := (GitExecutor{}).Execute(t.Context(),
				Plan{Actions: []Action{skipAction(kind, remote, target)}},
				RunOptions{DryRun: dryRun}, NoopProgressSink{}, NewInMemoryStateStore())
			if err != nil {
				t.Fatalf("%s dry-run=%t: Execute() error = %v", kind, dryRun, err)
			}
			if len(result.Skipped) != 1 || len(result.Succeeded)+len(result.Failed) != 0 {
				t.Errorf("%s dry-run=%t: result = %+v, want one skipped repository", kind, dryRun, result)
			}
			if after := state(); after != before {
				t.Errorf("%s dry-run=%t: repository changed\nbefore: %s\nafter: %s", kind, dryRun, before, after)
			}
			assertLocalWorkKept(t, edited)
		}
	}
}

func TestGitExecutorSkipClonesMissingRepository(t *testing.T) {
	remote, _, developCommit, _ := branchResolutionFixture(t)
	for _, kind := range []ActionType{ActionClone, ActionUpdate} {
		target := filepath.Join(t.TempDir(), "target")
		if _, err := (GitExecutor{}).executeOne(t.Context(), repo.NewClient(), nopGitLogger{},
			skipAction(kind, remote, target), RunOptions{}, NoopProgressSink{}); err != nil {
			t.Fatalf("%s: executeOne() error = %v", kind, err)
		}
		if got := strings.TrimSpace(gitFixture(t, target, "rev-parse", "HEAD")); got != developCommit {
			t.Errorf("%s: HEAD = %s, want %s", kind, got, developCommit)
		}
	}
}

func TestGitExecutorSkipRefusesNonGitDirectory(t *testing.T) {
	remote, _, _, _ := branchResolutionFixture(t)
	target := filepath.Join(t.TempDir(), "target")
	kept := writeLocalWork(t, target, "notes.txt")

	_, err := (GitExecutor{}).executeOne(t.Context(), repo.NewClient(), nopGitLogger{},
		skipAction(ActionClone, remote, target), RunOptions{}, NoopProgressSink{})

	assertRefusesTarget(t, err, target)
	assertLocalWorkKept(t, kept)
}

// Skip and reclone only clone here, and API callers may still pass the former
// name of reclone as a literal.
func TestToUpdateStrategyCloningStrategies(t *testing.T) {
	for _, strategy := range []Strategy{StrategySkip, StrategyReclone, "clone"} {
		got, err := toUpdateStrategy(Action{Type: ActionUpdate, Strategy: strategy})
		if err != nil || got != repo.StrategyClone {
			t.Errorf("toUpdateStrategy(%q) = %q, %v, want %q", strategy, got, err, repo.StrategyClone)
		}
	}
	if got, err := toUpdateStrategy(Action{Type: ActionUpdate, Strategy: "mirror"}); err == nil {
		t.Errorf("toUpdateStrategy(mirror) = %q, want an error", got)
	}
}
