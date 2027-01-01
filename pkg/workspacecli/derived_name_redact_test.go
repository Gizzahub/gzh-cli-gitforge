// Copyright (c) 2027 Gizzahub
// SPDX-License-Identifier: MIT

package workspacecli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gizzahub/gzh-cli-gitforge/internal/testutil"
)

// The derived name and path are saved and name the checkout directory, so the
// URL is the only place in the config that keeps the credentials.
func TestWorkspaceAdd_SavesNameWithoutCredentials(t *testing.T) {
	for url, want := range map[string]string{
		"https://u:SECRET@host.invalid":                         "host.invalid",
		"https://host.invalid/o/r.git?private_token=SECRET":     "r",
		"https://host.invalid/o/r.git?private_token=S/SECRET":   "r",
		"https://host.invalid/o/r.git?private_token=a#b/SECRET": "r",
		"ssh://git@host.invalid/o/r?access_token=SECRET":        "r",
		"https://u:SECRET@host.invalid/o/r.git":                 "r",
	} {
		dir := t.TempDir()
		cfg := filepath.Join(dir, DefaultConfigFile)
		if out, err := runAddCmdOutput(t, dir, "-c", cfg, url); err != nil {
			t.Errorf("add %q: %v\n%s", url, err, out)
			continue
		}
		config, err := loadOrCreateConfig(cfg)
		if err != nil {
			t.Fatal(err)
		}
		repos, _ := config["repositories"].([]any)
		if len(repos) != 1 {
			t.Errorf("add %q saved %v, want one repository", url, repos)
			continue
		}
		entry, _ := repos[0].(map[string]any)
		if entry["name"] != want || entry["path"] != "./"+want || entry["url"] != url {
			t.Errorf("add %q saved %v, want the name %q and the original URL", url, entry, want)
		}
	}
}

func TestPushErrorHidesCredentials(t *testing.T) {
	origin := testutil.TempWorktreeWithBareOrigin(t)
	hooks := t.TempDir()
	script := "#!/bin/sh\necho 'rejected by " + syncCredentialURL + "' >&2\nexit 1\n"
	if err := os.WriteFile(filepath.Join(hooks, "pre-push"), []byte(script), 0o755); err != nil { //nolint:gosec // a hook must be executable
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"commit", "-q", "--allow-empty", "-m", "local"},
		{"config", "core.hooksPath", hooks},
	} {
		args = append([]string{"-C", origin.Clone}, args...)
		if output, err := exec.CommandContext(t.Context(), "git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, output)
		}
	}

	got := pushOneRepo(t.Context(), pushTarget{Path: origin.Clone})
	if got.Error == nil || !strings.Contains(got.Error.Error(), "https://u:***@example.invalid/team/app.git") {
		t.Fatalf("push = %+v, want the redacted hook output", got)
	}
	if strings.Contains(got.Error.Error(), syncFakeToken) {
		t.Errorf("credentials in %q", got.Error)
	}
}
