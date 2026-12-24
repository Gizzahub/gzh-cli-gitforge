// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package reposync

import (
	"context"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/gizzahub/gzh-cli-gitforge/internal/testutil"
	repo "github.com/gizzahub/gzh-cli-gitforge/pkg/repository"
)

// A failed fetch used to be reported as healthy with network_status ok.
func TestCheckHealthReportsFailedFetch(t *testing.T) {
	dir := testutil.TempGitRepoWithCommit(t)
	opts := DiagnosticOptions{Parallel: 1, CheckWorkTree: true, FetchTimeout: 30 * time.Second}

	check := func(t *testing.T) RepoHealth {
		t.Helper()
		report, err := DiagnosticExecutor{Client: repo.NewClient()}.CheckHealth(
			context.Background(), []RepoSpec{{TargetPath: dir}}, opts,
		)
		if err != nil {
			t.Fatal(err)
		}
		return report.Results[0]
	}

	// Without a remote there is nothing to reach, which is not a failure.
	if got := check(t); got.NetworkStatus != NetworkOK {
		t.Errorf("no remote: network = %s (%v), want ok", got.NetworkStatus, got.Error)
	}

	missing := filepath.Join(t.TempDir(), "missing.git")
	cmd := exec.CommandContext(context.Background(), "git", "remote", "add", "origin", missing) // #nosec G204 -- test fixture with a fixed git command.
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git remote add: %v\n%s", err, out)
	}

	got := check(t)
	if got.NetworkStatus != NetworkUnreachable || got.HealthStatus != HealthUnreachable || got.Error == nil {
		t.Errorf("missing remote: network = %s, health = %s, error = %v, want unreachable with an error",
			got.NetworkStatus, got.HealthStatus, got.Error)
	}

	opts.FetchTimeout = time.Nanosecond
	if got := check(t); got.NetworkStatus != NetworkTimeout || got.HealthStatus != HealthUnreachable {
		t.Errorf("timeout: network = %s, health = %s, want timeout and unreachable", got.NetworkStatus, got.HealthStatus)
	}
}

func TestIsFetchAuthFailure(t *testing.T) {
	tests := []struct {
		name   string
		stderr string
		want   bool
	}{
		{"ssh key refused", "git@example.com: Permission denied (publickey).\nfatal: Could not read from remote repository.", true},
		{"https prompt disabled", "fatal: could not read Username for 'https://example.com': terminal prompts disabled", true},
		{"https refused", "fatal: Authentication failed for 'https://example.com/x.git/'", true},
		{"https forbidden", "fatal: unable to access 'https://example.com/x.git/': The requested URL returned error: 403", true},
		{"ssh connection refused", "ssh: connect to host example.com port 22: Connection refused\nfatal: Could not read from remote repository.", false},
		{"unknown host", "fatal: unable to access 'https://x.invalid/x.git/': Could not resolve host: x.invalid", false},
		{"unwritable repository", "error: cannot open '.git/FETCH_HEAD': Permission denied", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isFetchAuthFailure(tt.stderr); got != tt.want {
				t.Errorf("isFetchAuthFailure() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestURLUserInfoIsMasked(t *testing.T) {
	got := urlUserInfo.ReplaceAllString("unable to access 'https://user:secret@example.com/x.git'", "://***@")
	if want := "unable to access 'https://***@example.com/x.git'"; got != want {
		t.Errorf("masked = %q, want %q", got, want)
	}
}
