// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package reposync

import (
	"context"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gizzahub/gzh-cli-gitforge/internal/testutil"
)

type memoryHistory struct {
	mu sync.Mutex
	at map[string]time.Time
}

func (h *memoryHistory) FetchedAt(path string) (time.Time, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	at, ok := h.at[path]
	return at, ok
}

func (h *memoryHistory) RecordFetch(path string, at time.Time) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.at[path] = at
	return nil
}

func TestCheckHealthReusesOnlySuccessfulFetches(t *testing.T) {
	git := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.CommandContext(context.Background(), "git", args...) // #nosec G204 -- test fixture.
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	dir := testutil.TempGitRepoWithCommit(t)
	remote := filepath.Join(t.TempDir(), "remote.git")
	git(dir, "remote", "add", "origin", remote)

	history := &memoryHistory{at: map[string]time.Time{}}
	// FetchTimeout stays zero: filling in its default must keep the history.
	opts := DiagnosticOptions{FetchHistory: history}
	check := func(opts DiagnosticOptions) (*HealthReport, RepoHealth) {
		t.Helper()
		report, err := DiagnosticExecutor{}.CheckHealth(context.Background(), []RepoSpec{{TargetPath: dir}}, opts)
		if err != nil {
			t.Fatal(err)
		}
		return report, report.Results[0]
	}

	if _, got := check(opts); got.NetworkStatus != NetworkUnreachable {
		t.Fatalf("missing remote: network = %s, want unreachable", got.NetworkStatus)
	}
	if len(history.at) != 0 {
		t.Fatalf("a failed fetch was recorded: %v", history.at)
	}

	git(dir, "init", "--bare", remote)
	git(dir, "push", "-u", "origin", "HEAD")

	skip := DefaultDiagnosticOptions()
	skip.SkipFetch, skip.FetchHistory = true, history
	if _, got := check(skip); !got.ReusedFetchAt.IsZero() || len(history.at) != 0 {
		t.Fatalf("--skip-fetch used the history: %v, %v", got.ReusedFetchAt, history.at)
	}

	before := time.Now()
	report, got := check(opts)
	if got.NetworkStatus != NetworkOK || !got.ReusedFetchAt.IsZero() || len(history.at) != 1 {
		t.Fatalf("first check: network = %s, reused = %v, recorded = %d", got.NetworkStatus, got.ReusedFetchAt, len(history.at))
	}
	if count, _ := report.ReusedFetches(); count != 0 {
		t.Errorf("first check reports %d reused fetches", count)
	}

	// Without the remote only a reused fetch can succeed.
	git(dir, "remote", "set-url", "origin", remote+".gone")
	report, got = check(opts)
	if got.NetworkStatus != NetworkOK || got.HealthStatus != HealthHealthy || got.FetchDuration != 0 {
		t.Errorf("second check: network = %s, health = %s, fetch took %v", got.NetworkStatus, got.HealthStatus, got.FetchDuration)
	}
	if count, oldest := report.ReusedFetches(); count != 1 || oldest.Before(before) || oldest.After(time.Now()) {
		t.Errorf("second check: %d reused fetches since %v", count, oldest)
	}

	opts.FetchHistory = nil
	if _, got := check(opts); got.NetworkStatus != NetworkUnreachable {
		t.Errorf("without a history: network = %s, want unreachable", got.NetworkStatus)
	}
}

type countingProgress struct{ started, completed atomic.Int32 }

func (p *countingProgress) OnRepoStart(RepoSpec)      { p.started.Add(1) }
func (p *countingProgress) OnRepoComplete(RepoHealth) { p.completed.Add(1) }

// A zero FetchTimeout asks for the default timeout, not for default options.
func TestCheckHealthZeroTimeoutKeepsOtherOptions(t *testing.T) {
	dir := testutil.TempGitRepoWithCommit(t)
	cmd := exec.CommandContext(context.Background(), "git", "remote", "add", "origin", filepath.Join(t.TempDir(), "missing.git")) // #nosec G204 -- test fixture.
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git remote add: %v\n%s", err, out)
	}

	progress := &countingProgress{}
	report, err := DiagnosticExecutor{}.CheckHealth(context.Background(), []RepoSpec{{TargetPath: dir}},
		DiagnosticOptions{SkipFetch: true, Parallel: 1, Progress: progress})
	if err != nil {
		t.Fatal(err)
	}
	got := report.Results[0]
	// The remote does not exist, so only a skipped fetch leaves it reachable.
	if got.NetworkStatus == NetworkUnreachable || got.FetchDuration != 0 {
		t.Errorf("SkipFetch was lost: network = %s, fetch took %v", got.NetworkStatus, got.FetchDuration)
	}
	if started, completed := progress.started.Load(), progress.completed.Load(); started != 1 || completed != 1 {
		t.Errorf("Progress was lost: %d started, %d completed", started, completed)
	}
	if got.WorkTreeStatus != "" {
		t.Errorf("CheckWorkTree: false was lost: work tree = %s", got.WorkTreeStatus)
	}
	if got.Recommendation != "" {
		t.Errorf("IncludeRecommendations: false was lost: %q", got.Recommendation)
	}
}
