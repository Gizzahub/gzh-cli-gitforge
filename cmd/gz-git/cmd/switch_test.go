// Copyright (c) 2025 Gizzahub
// SPDX-License-Identifier: MIT

package cmd

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gizzahub/gzh-cli-gitforge/pkg/repository"
)

// captureStdout redirects os.Stdout for the duration of fn and returns what was written.
func captureStdout(t *testing.T, fn func()) (output string) {
	t.Helper()
	orig := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	type copied struct {
		output string
		err    error
	}
	copiedCh := make(chan copied, 1)
	go func() {
		var buf bytes.Buffer
		_, copyErr := io.Copy(&buf, r)
		closeErr := r.Close()
		if copyErr == nil {
			copyErr = closeErr
		}
		copiedCh <- copied{output: buf.String(), err: copyErr}
	}()
	os.Stdout = w
	defer func() {
		os.Stdout = orig
		if err := w.Close(); err != nil {
			t.Errorf("close captured stdout: %v", err)
		}
		result := <-copiedCh
		output = result.output
		if result.err != nil {
			t.Errorf("copy stdout: %v", result.err)
		}
	}()
	fn()
	return output
}

func TestCaptureStdoutReadsBeyondPipeCapacity(t *testing.T) {
	want := strings.Repeat("x", 256*1024)
	got := captureStdout(t, func() {
		if _, err := fmt.Fprint(os.Stdout, want); err != nil {
			t.Fatalf("write captured stdout: %v", err)
		}
	})
	if got != want {
		t.Fatalf("captured %d bytes, want %d", len(got), len(want))
	}
}

// TestDisplaySwitchResults_DefaultMode_ShowsRebaseInProgress verifies that a repo skipped
// because of an in-progress rebase remains visible in the default (non-verbose) switch
// output — previously the default-mode filter dropped it silently.
func TestDisplaySwitchResults_DefaultMode_ShowsRebaseInProgress(t *testing.T) {
	origVerbose := verbose
	verbose = false
	defer func() { verbose = origVerbose }()

	result := &repository.BulkSwitchResult{
		TotalScanned:   2,
		TotalProcessed: 2,
		TargetBranch:   "develop",
		Duration:       time.Millisecond,
		Summary: map[string]int{
			repository.StatusSwitched:         1,
			repository.StatusRebaseInProgress: 1,
		},
		Repositories: []repository.RepositorySwitchResult{
			{RelativePath: "clean-repo", Status: repository.StatusSwitched, Message: "switched to develop"},
			{RelativePath: "rebasing-repo", Status: repository.StatusRebaseInProgress, Message: "Repository has rebase in progress - skipping"},
		},
	}

	out := captureStdout(t, func() {
		displaySwitchResults(result, "default")
	})

	// The skipped repo must appear in the per-repo detail lines.
	if !strings.Contains(out, "rebasing-repo") {
		t.Errorf("default-mode output should list the rebase-in-progress repo; got:\n%s", out)
	}
	// The one-line summary must count it under the 'rebasing' bucket.
	if !strings.Contains(out, "rebasing") {
		t.Errorf("summary line should include the 'rebasing' bucket; got:\n%s", out)
	}
}

func TestSwitchPrimaryArgs(t *testing.T) {
	origPrimary, origFrom := switchPrimary, switchFrom
	t.Cleanup(func() { switchPrimary, switchFrom = origPrimary, origFrom })

	from := []string{"master", "main"}
	tests := []struct {
		name    string
		primary bool
		from    []string
		args    []string
		wantErr string
	}{
		{name: "branch", args: []string{"develop"}},
		{name: "branch and directory", args: []string{"develop", "."}},
		{name: "no branch", wantErr: "between 1 and 2"},
		{name: "from without primary", from: from, args: []string{"develop"}, wantErr: "--from requires --primary"},
		{name: "primary", primary: true, from: from},
		{name: "primary with directory", primary: true, from: from, args: []string{"."}},
		{name: "primary with branch and directory", primary: true, from: from, args: []string{"develop", "."}, wantErr: "at most 1"},
		{name: "primary without from", primary: true, wantErr: "--primary requires --from"},
		{name: "primary with empty from", primary: true, from: []string{""}, wantErr: "invalid --from branch"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			switchPrimary, switchFrom = tt.primary, tt.from
			err := validateSwitchArgs(switchCmd, tt.args)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("error = %v, want %q", err, tt.wantErr)
			}
		})
	}
}

func TestSwitchPrimaryExcludesCreateAndForce(t *testing.T) {
	for _, name := range []string{"create", "force"} {
		t.Run(name, func(t *testing.T) {
			for _, flag := range []string{"primary", name} {
				if err := switchCmd.Flags().Set(flag, "true"); err != nil {
					t.Fatal(err)
				}
			}
			t.Cleanup(func() {
				for _, flag := range []string{"primary", name} {
					if err := switchCmd.Flags().Set(flag, "false"); err != nil {
						t.Error(err)
					}
					switchCmd.Flags().Lookup(flag).Changed = false
				}
			})
			if err := switchCmd.ValidateFlagGroups(); err == nil || !strings.Contains(err.Error(), name) {
				t.Errorf("ValidateFlagGroups = %v, want it to refuse --primary with --%s", err, name)
			}
		})
	}
}

func TestSwitchPrimaryFollowsDeclaration(t *testing.T) {
	origPrimary, origFrom, origFlags, origVerbose := switchPrimary, switchFrom, switchFlags, verbose
	t.Cleanup(func() {
		switchPrimary, switchFrom, switchFlags, verbose = origPrimary, origFrom, origFlags, origVerbose
	})

	root := t.TempDir()
	git := func(dir string, args ...string) string {
		t.Helper()
		out, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	for name, declaration := range map[string]string{
		"declared":   "branch:\n  integrationBranch: [develop]\n",
		"undeclared": "branch: {}\n",
	} {
		dir := filepath.Join(root, name)
		if err := os.Mkdir(dir, 0o750); err != nil {
			t.Fatal(err)
		}
		git(dir, "init", "-q", "-b", "master")
		if err := os.WriteFile(filepath.Join(dir, ".gz-git.yaml"), []byte(declaration), 0o600); err != nil {
			t.Fatal(err)
		}
		git(dir, "add", ".")
		git(dir, "commit", "-qm", "init")
		git(dir, "branch", "develop")
	}

	verbose = false
	switchPrimary, switchFrom = true, []string{"master"}
	switchFlags.Format, switchFlags.Depth, switchFlags.Parallel, switchFlags.DryRun = "default", 1, 2, false
	var runErr error
	out := captureStdout(t, func() { runErr = runSwitch(switchCmd, []string{root}) })
	if runErr != nil {
		t.Fatalf("runSwitch: %v\n%s", runErr, out)
	}
	if got := git(filepath.Join(root, "declared"), "branch", "--show-current"); got != "develop" {
		t.Errorf("declared repository is on %q", got)
	}
	if got := git(filepath.Join(root, "undeclared"), "branch", "--show-current"); got != "master" {
		t.Errorf("undeclared repository moved to %q", got)
	}
	for _, want := range []string{"declared branch", "1 undeclared", "Switched from 'master' to 'develop'"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}
