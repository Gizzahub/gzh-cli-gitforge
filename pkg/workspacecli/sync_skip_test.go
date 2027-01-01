// Copyright (c) 2025 Gizzahub
// SPDX-License-Identifier: MIT

package workspacecli

import (
	"bytes"
	"path/filepath"
	"testing"

	"github.com/gizzahub/gzh-cli-gitforge/pkg/config"
	"github.com/gizzahub/gzh-cli-gitforge/pkg/reposync"
)

// A skipped repository is shown as skipped before the run, and a missing one
// stays an update that the executor turns into a clone.
func TestSettleActionsSkipStrategy(t *testing.T) {
	root := t.TempDir()
	runGit(t, root, "init", "existing")
	broken := filepath.Join(t.TempDir(), "broken.yaml")
	writeStrategyConfig(t, broken, "workspaces: [")

	for _, tc := range []struct {
		name, path string
		configs    []string
		want       reposync.ActionType
	}{
		{name: "existing repository", path: "existing", want: reposync.ActionSkip},
		{name: "missing repository", path: "missing", want: reposync.ActionUpdate},
		{name: "unknown access keeps skip", path: "existing", configs: []string{broken}, want: reposync.ActionSkip},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, _, _ := settleActions([]reposync.Action{{
				Repo:     reposync.RepoSpec{Name: tc.path, TargetPath: tc.path},
				Type:     reposync.ActionUpdate,
				Strategy: reposync.StrategySkip,
			}}, root, tc.configs)
			if len(got) != 1 || got[0].Type != tc.want || got[0].Strategy != reposync.StrategySkip {
				t.Fatalf("actions = %+v, want one %q with the skip strategy", got, tc.want)
			}
		})
	}
}

// Read-only access always pulls, so a declared skip gives way too.
func TestWorkspaceSyncStrategyReadOnlyPullsOverSkip(t *testing.T) {
	ws := &config.Workspace{
		Access: config.WorkspaceAccessReadOnly,
		Sync:   &config.SyncConfig{Strategy: "skip"},
	}
	if got, err := workspaceSyncStrategy(ws, nil, ""); err != nil || got != reposync.StrategyPull {
		t.Fatalf("workspaceSyncStrategy() = %q, %v, want %q", got, err, reposync.StrategyPull)
	}
}

// --push leaves a skipped repository alone as well.
func TestCollectPushTargetsLeavesOutSkippedRepositories(t *testing.T) {
	work := localWorkFixture(t)
	result := reposync.ExecutionResult{Skipped: []reposync.ActionResult{{Action: reposync.Action{
		Repo:     reposync.RepoSpec{Name: "app", TargetPath: work.clone},
		Type:     reposync.ActionSkip,
		Strategy: reposync.StrategySkip,
	}}}}
	if targets := collectPushTargets(result, "", nil); len(targets) != 0 {
		t.Errorf("push targets = %+v, want none", targets)
	}
}

// The preview lists no child config that the run would not reach: a skipped
// repository is not read, so neither is a config inside it.
func TestScanForChildConfigsLeavesOutSkippedRepositories(t *testing.T) {
	repo := t.TempDir()
	writeStrategyConfig(t, filepath.Join(repo, DefaultConfigFile), "repositories: []\n")
	for _, tc := range []struct {
		action reposync.ActionType
		want   bool
	}{
		{action: reposync.ActionUpdate, want: true},
		{action: reposync.ActionSkip},
	} {
		var out bytes.Buffer
		scanForChildConfigs(&out, []reposync.Action{{
			Repo: reposync.RepoSpec{Name: "app", TargetPath: repo},
			Type: tc.action,
		}}, recursiveSyncOpts{MaxDepth: 3, Visited: map[string]bool{}})
		if got := bytes.Contains(out.Bytes(), []byte(repo)); got != tc.want {
			t.Errorf("%s: preview lists the repository = %v, want %v\n%s", tc.action, got, tc.want, out.String())
		}
	}
}

// A skipped repository is not read, so a dry run reports the config workspace
// in it as not synced, like the real run does.
func TestDropTargetsKeepsSkippedRepositories(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "sub")
	for _, tc := range []struct {
		action reposync.ActionType
		want   int
	}{
		{action: reposync.ActionUpdate, want: 0},
		{action: reposync.ActionSkip, want: 1},
		{action: reposync.ActionDelete, want: 1},
	} {
		got := dropTargets([]string{dir}, []reposync.Action{{
			Repo: reposync.RepoSpec{Name: "sub", TargetPath: dir},
			Type: tc.action,
		}}, root)
		if len(got) != tc.want {
			t.Errorf("%s: unsynced = %v, want %d", tc.action, got, tc.want)
		}
	}
}
