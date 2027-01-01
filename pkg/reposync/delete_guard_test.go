// Copyright (c) 2025 Gizzahub
// SPDX-License-Identifier: MIT

package reposync

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The plan can be older than the directory, so the executor checks again.
func TestExecuteDeleteChecksTarget(t *testing.T) {
	for _, tc := range []struct {
		name     string
		prepare  func(t *testing.T, target string)
		wantKept bool
	}{
		{name: "git repository", prepare: func(t *testing.T, target string) {
			t.Helper()
			if err := os.MkdirAll(filepath.Join(target, ".git"), 0o755); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "missing target", prepare: func(*testing.T, string) {}},
		{name: "folder without a repository", wantKept: true, prepare: func(t *testing.T, target string) {
			t.Helper()
			if err := os.MkdirAll(target, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(target, "notes.txt"), []byte("mine\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target := filepath.Join(t.TempDir(), "old")
			tc.prepare(t, target)

			plan := Plan{Actions: []Action{{Repo: RepoSpec{Name: "old", TargetPath: target}, Type: ActionDelete}}}
			result, err := GitExecutor{}.Execute(context.Background(), plan, RunOptions{Parallel: 1}, NoopProgressSink{}, NewInMemoryStateStore())
			if err != nil {
				t.Fatal(err)
			}

			if !tc.wantKept {
				if len(result.Succeeded) != 1 || len(result.Failed) != 0 {
					t.Fatalf("result = %+v, want one success", result)
				}
				if _, err := os.Stat(target); !os.IsNotExist(err) {
					t.Errorf("target still exists (%v)", err)
				}
				return
			}

			if len(result.Failed) != 1 || result.Failed[0].Error == nil {
				t.Fatalf("result = %+v, want one failure", result)
			}
			if msg := result.Failed[0].Error.Error(); !strings.Contains(msg, "refusing to delete") || !strings.Contains(msg, filepath.Base(target)) {
				t.Errorf("error = %q, want a refusal that names the folder", msg)
			}
			if got, err := os.ReadFile(filepath.Join(target, "notes.txt")); err != nil || string(got) != "mine\n" {
				t.Errorf("notes.txt = %q, %v, want it unchanged", got, err)
			}
		})
	}
}

// A kept folder is reported but is no action, also when a run is resumed.
func TestOrchestratorReportsKeptDirectories(t *testing.T) {
	root := t.TempDir()
	folder := filepath.Join(root, "notes")
	if err := os.Mkdir(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	app := RepoSpec{Name: "app", TargetPath: filepath.Join(root, "app"), Strategy: StrategySkip}
	if err := os.MkdirAll(filepath.Join(app.TargetPath, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	want := []KeptDirectory{{Path: folder, Reason: "not a git repository"}}

	runner := NewOrchestrator(FSPlanner{}, GitExecutor{}, NewInMemoryStateStore())
	result, err := runner.Run(context.Background(), RunRequest{
		PlanRequest: PlanRequest{
			Input:   PlanInput{Repos: []RepoSpec{app}},
			Options: PlanOptions{CleanupOrphans: true, Roots: []string{root}},
		},
		RunOptions: RunOptions{Parallel: 1},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(result.Kept, want) {
		t.Errorf("kept = %+v, want %+v", result.Kept, want)
	}
	if n := len(result.Succeeded) + len(result.Failed) + len(result.Skipped); n != 1 {
		t.Errorf("result has %d actions, want only app: %+v", n, result)
	}

	done := RunState{Items: []RunStateItem{{Repo: app, Status: RunStatusDone}}}
	if plan := filterCompleted(Plan{Kept: want}, done); !slices.Equal(plan.Kept, want) {
		t.Errorf("kept after resume = %+v, want %+v", plan.Kept, want)
	}
}
