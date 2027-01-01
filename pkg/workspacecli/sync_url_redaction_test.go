// Copyright (c) 2025 Gizzahub
// SPDX-License-Identifier: MIT

package workspacecli

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gizzahub/gzh-cli-gitforge/pkg/config"
	"github.com/gizzahub/gzh-cli-gitforge/pkg/reposync"
)

const (
	syncFakeToken     = "FAKESECRET"
	syncCredentialURL = "https://u:" + syncFakeToken + "@example.invalid/team/app.git"
)

// TestPlanGitWorkspacesHidesURLCredentials covers the planning message. The
// planned action must keep the original URL, because the clone uses it.
func TestPlanGitWorkspacesHidesURLCredentials(t *testing.T) {
	configDir := t.TempDir()
	cfg := &config.Config{
		ConfigPath: filepath.Join(configDir, DefaultConfigFile),
		Workspaces: map[string]*config.Workspace{
			"app": {Type: config.WorkspaceTypeGit, URL: syncCredentialURL, Path: "app"},
		},
	}

	var out bytes.Buffer
	actions, err := planGitWorkspaces(context.Background(), cfg, configDir, nil, &out, "", true)
	if err != nil {
		t.Fatal(err)
	}

	assertSyncURLRedacted(t, out.String(), "Planning git workspace 'app' (https://")
	if len(actions) != 1 || actions[0].Repo.CloneURL != syncCredentialURL {
		t.Errorf("planned actions = %+v, want one that keeps the original clone URL", actions)
	}
}

// TestDisplayRepoChangeHidesURLCredentials covers the clone line of the
// detailed preview.
func TestDisplayRepoChangeHidesURLCredentials(t *testing.T) {
	var out bytes.Buffer
	displayRepoChange(&out, RepoChanges{
		RepoName: "app",
		Action:   reposync.ActionClone,
		URL:      syncCredentialURL,
	})

	assertSyncURLRedacted(t, out.String(), "→ https://")
}

// assertSyncURLRedacted checks that the line starting with prefix is printed
// with its host and path, and that the token is not in the output.
func assertSyncURLRedacted(t *testing.T, output, prefix string) {
	t.Helper()
	if strings.Contains(output, syncFakeToken) {
		t.Errorf("output contains the token:\n%s", output)
	}
	for _, want := range []string{prefix, "@example.invalid/team/app.git"} {
		if !strings.Contains(output, want) {
			t.Errorf("output missing %q:\n%s", want, output)
		}
	}
}
