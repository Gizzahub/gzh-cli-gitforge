// Copyright (c) 2027 Gizzahub
// SPDX-License-Identifier: MIT

package reposync

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gizzahub/gzh-cli-gitforge/internal/testutil"
)

func redactionGit(t *testing.T, repo string, args ...string) {
	t.Helper()
	if out, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v (%s)", args, err, out)
	}
}

// failingHookRepo returns a repository with the extra branch "topic", whose
// checkout fails in a hook that prints a URL with credentials.
func failingHookRepo(t *testing.T) string {
	t.Helper()
	repo := testutil.TempGitRepoWithCommit(t)
	hooks := t.TempDir()
	script := "#!/bin/sh\necho 'rejected by https://u:FAKESECRET@forge.invalid/r.git' >&2\nexit 1\n"
	if err := os.WriteFile(filepath.Join(hooks, "post-checkout"), []byte(script), 0o755); err != nil { //nolint:gosec // a hook must be executable
		t.Fatal(err)
	}
	redactionGit(t, repo, "branch", "topic")
	redactionGit(t, repo, "config", "core.hooksPath", hooks)
	return repo
}

func TestCheckoutErrorsHideCredentials(t *testing.T) {
	check := func(t *testing.T, err error, want ...string) {
		t.Helper()
		if err == nil {
			t.Fatal("no error")
		}
		for _, text := range want {
			if !strings.Contains(err.Error(), text) {
				t.Errorf("error = %q, want %q in it", err, text)
			}
		}
		if strings.Contains(err.Error(), "FAKESECRET") {
			t.Errorf("credentials in %q", err)
		}
	}

	t.Run("fetch", func(t *testing.T) {
		repo := testutil.TempGitRepoWithCommit(t)
		// git repeats the path of a missing local repository.
		missing := "file://" + filepath.Join(t.TempDir(), "r.git") + "?url=https://u:FAKESECRET@forge.invalid/r.git"
		redactionGit(t, repo, "remote", "add", "origin", missing)
		err := checkoutResolvedBranchBeforeUpdate(t.Context(), repo, "topic", nil, false)
		check(t, err, "fetch configured branch", "https://u:***@forge.invalid/r.git")
	})

	t.Run("switch", func(t *testing.T) {
		repo := failingHookRepo(t)
		redactionGit(t, repo, "remote", "add", "origin", repo)
		err := checkoutResolvedBranchBeforeUpdate(t.Context(), repo, "topic", nil, false)
		check(t, err, "switch to configured branch", "https://u:***@forge.invalid/r.git")
	})

	t.Run("checkout", func(t *testing.T) {
		_, err := checkoutBranch(t.Context(), failingHookRepo(t), "topic", nopGitLogger{})
		check(t, err, "git checkout topic failed", "https://u:***@forge.invalid/r.git")
	})
}
