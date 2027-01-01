// Copyright (c) 2027 Gizzahub
// SPDX-License-Identifier: MIT

package repository

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gizzahub/gzh-cli-gitforge/internal/gitcmd"
	"github.com/gizzahub/gzh-cli-gitforge/internal/testutil"
)

// The derived name becomes a directory, so it must be usable and not merely
// masked.
func TestExtractRepoNameLeavesOutCredentials(t *testing.T) {
	for url, want := range map[string]string{
		"https://forge.invalid/o/r.git?private_token=SECRET":     "r",
		"https://forge.invalid/o/r.git?private_token=SEC/SECRET": "r",
		"https://forge.invalid/o/r?ref=a&access_token=SECRET":    "r",
		"git@forge.invalid:o/r.git?private_token=SECRET":         "r",
		"git@forge.invalid:r.git?private_token=SECRET":           "r",
		"ssh://git@forge.invalid/o/r.git?private_token=SECRET":   "r",
		"https://forge.invalid/o/r.git?private_token=a#b/SECRET": "r",
		"//u:SECRET@forge.invalid":                               "forge.invalid",
		"org/u:SECRET@forge.invalid":                             "forge.invalid",
		"https://u:SECRET@forge.invalid":                         "forge.invalid",
		"https://u:SEC/SECRET@forge.invalid":                     "forge.invalid",
		"https://u:SECRET@forge.invalid/o/r.git":                 "r",
		// Without a credential in it the name stays as it was.
		"https://forge.invalid/o/r.git":   "r",
		"https://forge.invalid/o/r?ref=a": "r?ref=a",
		"git@forge.invalid:r.git":         "r",
		"/srv/a:b/repo@v1":                "repo@v1",
	} {
		got, err := ExtractRepoNameFromURL(url)
		if err != nil || got != want {
			t.Errorf("ExtractRepoNameFromURL(%q) = %q, %v; want %q", url, got, err, want)
		}
	}

	for _, url := range []string{"https://u:SECRET", "https://forge.invalid/?private_token=SECRET"} {
		name, err := ExtractRepoNameFromURL(url)
		if err == nil {
			t.Errorf("ExtractRepoNameFromURL(%q) = %q, want an error", url, name)
			continue
		}
		assertNoSecret(t, "error", err.Error())
	}
}

func TestCommitErrorHidesToken(t *testing.T) {
	dir := testutil.TempGitRepoWithCommit(t)
	hooks := t.TempDir()
	script := "#!/bin/sh\necho 'rejected by https://u:SECRET@forge.invalid/r.git' >&2\nexit 1\n"
	if err := os.WriteFile(filepath.Join(hooks, "pre-commit"), []byte(script), 0o755); err != nil { //nolint:gosec // a hook must be executable
		t.Fatal(err)
	}
	if out, err := exec.CommandContext(t.Context(), "git", "-C", dir, "config", "core.hooksPath", hooks).CombinedOutput(); err != nil {
		t.Fatalf("git config: %v (%s)", err, out)
	}
	if err := os.WriteFile(filepath.Join(dir, "new.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	_, err := (&client{executor: gitcmd.NewExecutor()}).executeCommit(t.Context(), dir, "add", StageAll, nil)
	if err == nil || !strings.Contains(err.Error(), "https://u:***@forge.invalid/r.git") {
		t.Fatalf("error = %v, want the redacted hook output", err)
	}
	assertNoSecret(t, "error", err.Error())
}
