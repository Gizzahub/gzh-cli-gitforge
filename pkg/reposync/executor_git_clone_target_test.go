// Copyright (c) 2025 Gizzahub
// SPDX-License-Identifier: MIT

package reposync

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gizzahub/gzh-cli-gitforge/pkg/provider"
	repo "github.com/gizzahub/gzh-cli-gitforge/pkg/repository"
)

const localWork = "local work\n"

// writeLocalWork puts an untracked file in dir, which has no git repository.
func writeLocalWork(t *testing.T, dir, name string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(localWork), 0o600); err != nil {
		t.Fatalf("write local work: %v", err)
	}
	return path
}

func assertLocalWorkKept(t *testing.T, path string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("local work was lost: %v", err)
	}
	if string(got) != localWork {
		t.Errorf("local work = %q, want %q", got, localWork)
	}
}

func assertRefusesTarget(t *testing.T, err error, target string) {
	t.Helper()
	var occupied *cloneTargetOccupiedError
	if !errors.As(err, &occupied) {
		t.Fatalf("error = %v, want cloneTargetOccupiedError", err)
	}
	if !strings.Contains(err.Error(), target) {
		t.Errorf("error = %q, want it to name %q", err, target)
	}
}

func cloneAction(remote, target string, strategy Strategy) Action {
	return Action{
		Type: ActionClone, Strategy: strategy,
		Repo: RepoSpec{Name: "fixture", CloneURL: remote, TargetPath: target, Branch: "develop"},
	}
}

func TestGitExecutorClonePreservesNonEmptyDirectory(t *testing.T) {
	remote, _, _, _ := branchResolutionFixture(t)

	for _, strategy := range []Strategy{"", StrategyReset, StrategyPull, StrategyFetch, StrategyRebase} {
		for _, name := range []string{"notes.txt", ".env"} {
			t.Run(string(strategy)+"/"+name, func(t *testing.T) {
				target := filepath.Join(t.TempDir(), "target")
				kept := writeLocalWork(t, target, name)

				result, err := (GitExecutor{}).runCloneOrUpdate(t.Context(), repo.NewClient(), nopGitLogger{},
					cloneAction(remote, target, strategy), RunOptions{MaxRetries: 2}, NoopProgressSink{})

				assertRefusesTarget(t, err, target)
				if result.Error == nil || !strings.Contains(result.Message, target) {
					t.Errorf("result = %+v, want an error and a message naming %q", result, target)
				}
				assertLocalWorkKept(t, kept)
			})
		}
	}
}

func TestGitExecutorClonePreservesRegularFile(t *testing.T) {
	remote, _, _, _ := branchResolutionFixture(t)
	target := writeLocalWork(t, t.TempDir(), "target")

	_, err := (GitExecutor{}).runCloneOrUpdate(t.Context(), repo.NewClient(), nopGitLogger{},
		cloneAction(remote, target, StrategyReset), RunOptions{}, NoopProgressSink{})

	assertRefusesTarget(t, err, target)
	assertLocalWorkKept(t, target)
}

func TestGitExecutorClonesIntoMissingOrEmptyDirectory(t *testing.T) {
	remote, _, developCommit, _ := branchResolutionFixture(t)

	for _, empty := range []bool{false, true} {
		target := filepath.Join(t.TempDir(), "target")
		if empty {
			if err := os.Mkdir(target, 0o755); err != nil {
				t.Fatalf("mkdir: %v", err)
			}
		}
		_, err := (GitExecutor{}).runCloneOrUpdate(t.Context(), repo.NewClient(), nopGitLogger{},
			cloneAction(remote, target, StrategyReset), RunOptions{}, NoopProgressSink{})
		if err != nil {
			t.Fatalf("empty=%t: runCloneOrUpdate() error = %v", empty, err)
		}
		if got := strings.TrimSpace(gitFixture(t, target, "rev-parse", "HEAD")); got != developCommit {
			t.Errorf("empty=%t: HEAD = %s, want %s", empty, got, developCommit)
		}
	}
}

func TestGitExecutorClonesIntoRelativeTarget(t *testing.T) {
	remote, _, developCommit, _ := branchResolutionFixture(t)

	for _, target := range []string{filepath.Join("..", "repos", "fixture"), "-fixture"} {
		t.Run(target, func(t *testing.T) {
			work := filepath.Join(t.TempDir(), "work")
			if err := os.Mkdir(work, 0o755); err != nil {
				t.Fatalf("mkdir: %v", err)
			}
			t.Chdir(work)

			_, err := (GitExecutor{}).runCloneOrUpdate(t.Context(), repo.NewClient(), nopGitLogger{},
				cloneAction(remote, target, StrategyReset), RunOptions{}, NoopProgressSink{})
			if err != nil {
				t.Fatalf("runCloneOrUpdate() error = %v", err)
			}
			if got := strings.TrimSpace(gitFixture(t, filepath.Join(work, target), "rev-parse", "HEAD")); got != developCommit {
				t.Errorf("HEAD = %s, want %s", got, developCommit)
			}
		})
	}
}

func TestGitExecutorReclonePreservesNonGitDirectory(t *testing.T) {
	remote, _, _, _ := branchResolutionFixture(t)
	for _, actionType := range []ActionType{ActionClone, ActionUpdate} {
		for _, strategy := range []Strategy{StrategyReclone, "clone"} {
			t.Run(string(actionType)+"/"+string(strategy), func(t *testing.T) {
				target := filepath.Join(t.TempDir(), "target")
				kept := writeLocalWork(t, target, "notes.txt")
				action := cloneAction(remote, target, strategy)
				action.Type = actionType

				_, err := (GitExecutor{}).runCloneOrUpdate(t.Context(), repo.NewClient(), nopGitLogger{},
					action, RunOptions{}, NoopProgressSink{})
				assertRefusesTarget(t, err, target)
				assertLocalWorkKept(t, kept)
			})
		}
	}
}

func TestGitExecutorRecloneReplacesRepository(t *testing.T) {
	for _, actionType := range []ActionType{ActionClone, ActionUpdate} {
		for _, strategy := range []Strategy{StrategyReclone, "clone"} {
			t.Run(string(actionType)+"/"+string(strategy), func(t *testing.T) {
				remote, target, developCommit, _ := branchResolutionFixture(t)
				replaced := writeLocalWork(t, target, "notes.txt")
				action := cloneAction(remote, target, strategy)
				action.Type = actionType

				_, err := (GitExecutor{}).runCloneOrUpdate(t.Context(), repo.NewClient(), nopGitLogger{},
					action, RunOptions{}, NoopProgressSink{})
				if err != nil {
					t.Fatalf("runCloneOrUpdate() error = %v", err)
				}
				if got := strings.TrimSpace(gitFixture(t, target, "rev-parse", "HEAD")); got != developCommit {
					t.Errorf("HEAD = %s, want %s", got, developCommit)
				}
				if _, err := os.Stat(replaced); !os.IsNotExist(err) {
					t.Errorf("stat replaced file error = %v, want not exist", err)
				}
			})
		}
	}
}

func TestGitExecutorRejectsUnknownStrategy(t *testing.T) {
	remote, target, _, _ := branchResolutionFixture(t)
	kept := writeLocalWork(t, target, "notes.txt")
	before := gitFixture(t, target, "rev-parse", "HEAD")
	action := cloneAction(remote, target, "merge")
	action.Type = ActionUpdate

	_, err := (GitExecutor{}).runCloneOrUpdate(t.Context(), repo.NewClient(), nopGitLogger{},
		action, RunOptions{}, NoopProgressSink{})
	if err == nil || !strings.Contains(err.Error(), `unknown strategy "merge"`) {
		t.Errorf("error = %v, want unknown strategy", err)
	}
	if got := gitFixture(t, target, "rev-parse", "HEAD"); got != before {
		t.Errorf("HEAD = %s, want unchanged %s", got, before)
	}
	assertLocalWorkKept(t, kept)
}

// cloneHookClient runs before in place of the moment between the target check
// and git clone.
type cloneHookClient struct {
	repo.Client
	before func(attempt int) error
	calls  int
}

func (c *cloneHookClient) Clone(ctx context.Context, opts repo.CloneOptions) (*repo.Repository, error) {
	c.calls++
	if err := c.before(c.calls); err != nil {
		return nil, err
	}
	return c.Client.Clone(ctx, opts)
}

func TestGitExecutorClonePreservesFilesCreatedAfterCheck(t *testing.T) {
	remote, _, _, _ := branchResolutionFixture(t)
	target := filepath.Join(t.TempDir(), "target")
	var kept string
	client := &cloneHookClient{Client: repo.NewClient(), before: func(int) error {
		kept = writeLocalWork(t, target, "notes.txt")
		return nil
	}}

	_, err := (GitExecutor{}).runCloneOrUpdate(t.Context(), client, nopGitLogger{},
		cloneAction(remote, target, StrategyReset), RunOptions{}, NoopProgressSink{})
	if err == nil {
		t.Fatal("runCloneOrUpdate() error = nil, want git clone to refuse the directory")
	}
	assertLocalWorkKept(t, kept)
}

func TestGitExecutorCloneRetryKeepsFirstErrorWhenTargetIsOccupied(t *testing.T) {
	remote, _, _, _ := branchResolutionFixture(t)
	target := filepath.Join(t.TempDir(), "target")
	errCheckout := errors.New("clone succeeded, but checkout failed")
	var kept string
	client := &cloneHookClient{Client: repo.NewClient(), before: func(int) error {
		kept = writeLocalWork(t, target, "partial.txt")
		return errCheckout
	}}

	_, err := (GitExecutor{}).runCloneOrUpdate(t.Context(), client, nopGitLogger{},
		cloneAction(remote, target, StrategyReset), RunOptions{MaxRetries: 3}, NoopProgressSink{})

	assertRefusesTarget(t, err, target)
	if !errors.Is(err, errCheckout) {
		t.Errorf("error = %v, want it to keep %v", err, errCheckout)
	}
	if client.calls != 1 {
		t.Errorf("clone attempts = %d, want 1", client.calls)
	}
	assertLocalWorkKept(t, kept)
}

func TestPlannedClonePreservesNonGitDirectory(t *testing.T) {
	remote, _, _, _ := branchResolutionFixture(t)
	root := t.TempDir()
	target := filepath.Join(root, "fixture")
	kept := writeLocalWork(t, target, "notes.txt")

	planners := map[string]struct {
		planner Planner
		request PlanRequest
	}{
		"forge": {
			planner: NewForgePlanner(&mockForgeProvider{
				name:     "gitea",
				orgRepos: []*provider.Repository{{Name: "fixture", FullName: "acme/fixture", CloneURL: remote}},
			}, ForgePlannerConfig{TargetPath: root, Organization: "acme", CloneProto: "https"}),
			request: PlanRequest{Options: PlanOptions{DefaultStrategy: StrategyPull}},
		},
		"fs": {
			planner: FSPlanner{},
			request: PlanRequest{
				Input:   PlanInput{Repos: []RepoSpec{{Name: "fixture", CloneURL: remote, TargetPath: target}}},
				Options: PlanOptions{DefaultStrategy: StrategyPull},
			},
		},
	}
	for name, tt := range planners {
		t.Run(name, func(t *testing.T) {
			plan, err := tt.planner.Plan(t.Context(), tt.request)
			if err != nil {
				t.Fatalf("Plan() error = %v", err)
			}
			if len(plan.Actions) != 1 || plan.Actions[0].Type != ActionClone {
				t.Fatalf("plan = %+v, want one clone action", plan.Actions)
			}
			_, err = (GitExecutor{}).runCloneOrUpdate(t.Context(), repo.NewClient(), nopGitLogger{},
				plan.Actions[0], RunOptions{}, NoopProgressSink{})
			assertRefusesTarget(t, err, target)
			assertLocalWorkKept(t, kept)
		})
	}
}
