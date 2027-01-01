// Copyright (c) 2025 Gizzahub
// SPDX-License-Identifier: MIT

package workspacecli

import (
	"bytes"
	"context"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gizzahub/gzh-cli-gitforge/pkg/config"
	"github.com/gizzahub/gzh-cli-gitforge/pkg/reposync"
	"github.com/gizzahub/gzh-cli-gitforge/pkg/reposynccli"
)

// TestFlatConfigResolvesRelativePathsAgainstConfigDir pins ISSUE-86: a
// relative `repositories:` path is placed under the directory of the config
// that lists it, not the working directory; absolute paths are kept.
func TestFlatConfigResolvesRelativePathsAgainstConfigDir(t *testing.T) {
	configDir := t.TempDir()
	elsewhere := filepath.Join(t.TempDir(), "elsewhere")
	home := t.TempDir()
	t.Setenv("HOME", home)
	req := reposync.PlanRequest{Input: reposync.PlanInput{Repos: []reposync.RepoSpec{
		{Name: "lib", CloneURL: "https://example.invalid/lib.git", TargetPath: "lib"},
		{Name: "nested", CloneURL: "https://example.invalid/nested.git", TargetPath: filepath.Join("deps", "nested")},
		{Name: "abs", CloneURL: "https://example.invalid/abs.git", TargetPath: elsewhere},
		{Name: "home", CloneURL: "https://example.invalid/home.git", TargetPath: "~/src/home"},
		// `.` is the devbox once resolved against it, so the devbox filter drops it.
		{Name: "self", CloneURL: "https://example.invalid/self.git", TargetPath: "."},
	}}}

	want := map[string]string{
		"lib":    filepath.Join(configDir, "lib"),
		"nested": filepath.Join(configDir, "deps", "nested"),
		"abs":    elsewhere,
		"home":   filepath.Join(home, "src", "home"),
	}
	actions := createActionsFromFlatConfig(req, configDir)
	if len(actions) != len(want) {
		t.Fatalf("createActionsFromFlatConfig() = %+v, want %d actions", actions, len(want))
	}
	for _, action := range actions {
		if got := action.Repo.TargetPath; got != want[action.Repo.Name] {
			t.Errorf("%s: TargetPath = %q, want %q", action.Repo.Name, got, want[action.Repo.Name])
		}
	}
}

// TestConfigPlannerResolvesChildRepositoriesAgainstChildDir covers the
// child side of ISSUE-86: a child config's repository without a path is
// planned inside the child, and a child entry at `..` is the devbox seen
// from the child, so the enclosing-config guard drops it whatever the
// working directory is.
func TestConfigPlannerResolvesChildRepositoriesAgainstChildDir(t *testing.T) {
	f := childWorkspaceFixture(t)
	childConfig := "repositories:\n  - name: lib\n    url: " + f.deadOrigin + "\n  - name: up\n    url: " + f.deadOrigin + "\n    path: ..\n"
	if err := os.WriteFile(filepath.Join(f.child, DefaultConfigFile), []byte(childConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{ConfigPath: f.configPath, Workspaces: map[string]*config.Workspace{
		"child": {Path: "child", Sync: &config.SyncConfig{Recursive: true}},
	}}

	var out bytes.Buffer
	actions, err := planConfigWorkspacesWithDryRun(context.Background(), cfg, f.configDir, &out, "", true, new([]reposync.KeptDirectory))
	if err != nil {
		t.Fatalf("planConfigWorkspacesWithDryRun: %v\n%s", err, out.String())
	}
	if len(actions) != 1 || actions[0].Repo.Name != "lib" {
		t.Fatalf("planned %+v, want only lib\n%s", actions, out.String())
	}
	if got, want := actions[0].Repo.TargetPath, filepath.Join(f.child, "lib"); got != want {
		t.Errorf("lib TargetPath = %q, want %q", got, want)
	}
	if !strings.Contains(out.String(), "Skipping 'up' in workspace 'child'") {
		t.Errorf("child entry at `..` was not refused:\n%s", out.String())
	}
}

// TestConfigDirSpecLoaderPlacesPathsLikeSync covers the status side of
// ISSUE-86: `workspace status` and `quicksync --check` load through
// reposynccli's loader, which keeps paths relative, so the wrapper resolves
// them against the config directory, where sync placed them, whatever the
// working directory is.
func TestConfigDirSpecLoaderPlacesPathsLikeSync(t *testing.T) {
	configDir := t.TempDir()
	elsewhere := filepath.Join(t.TempDir(), "elsewhere")
	configPath := filepath.Join(configDir, DefaultConfigFile)
	body := "repositories:\n  - name: lib\n    url: https://example.invalid/lib.git\n  - name: abs\n    url: https://example.invalid/abs.git\n    path: " + elsewhere + "\n"
	if err := os.WriteFile(configPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())

	data, err := configDirSpecLoader{base: reposynccli.FileSpecLoader{}}.Load(context.Background(), configPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := map[string]string{"lib": filepath.Join(configDir, "lib"), "abs": elsewhere}
	if len(data.Plan.Input.Repos) != len(want) {
		t.Fatalf("repos = %+v, want %d", data.Plan.Input.Repos, len(want))
	}
	for _, repo := range data.Plan.Input.Repos {
		if repo.TargetPath != want[repo.Name] {
			t.Errorf("%s: TargetPath = %q, want %q", repo.Name, repo.TargetPath, want[repo.Name])
		}
	}
}

// TestConfigDirSpecLoaderAcceptsRelativeConfigPath covers `status -c` with a
// relative path that names a directory: a workspaces config's paths are
// already joined with that directory by the base loader, so they must not
// be joined with it again.
func TestConfigDirSpecLoaderAcceptsRelativeConfigPath(t *testing.T) {
	root := t.TempDir()
	devbox := filepath.Join(root, "devbox")
	sub := filepath.Join(devbox, "sub")
	if err := os.MkdirAll(sub, 0o750); err != nil {
		t.Fatal(err)
	}
	body := "workspaces:\n  ws:\n    type: git\n    path: ws\n    url: https://example.invalid/ws.git\n"
	if err := os.WriteFile(filepath.Join(devbox, DefaultConfigFile), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct{ cwd, configPath string }{
		{root, filepath.Join("devbox", DefaultConfigFile)},
		{sub, filepath.Join("..", DefaultConfigFile)},
	} {
		t.Chdir(tc.cwd)
		data, err := configDirSpecLoader{base: reposynccli.FileSpecLoader{}}.Load(context.Background(), tc.configPath)
		if err != nil {
			t.Fatalf("%s: Load: %v", tc.configPath, err)
		}
		if len(data.Plan.Input.Repos) != 1 {
			t.Fatalf("%s: repos = %+v, want 1", tc.configPath, data.Plan.Input.Repos)
		}
		if got, want := data.Plan.Input.Repos[0].TargetPath, filepath.Join(devbox, "ws"); got != want {
			t.Errorf("%s from %s: TargetPath = %q, want %q", tc.configPath, tc.cwd, got, want)
		}
	}
}

// TestGzhYamlStatusAndSyncUseSamePath loads one gzh.yaml list the way
// `workspace status` and `workspace sync` do and compares where they place it.
func TestGzhYamlStatusAndSyncUseSamePath(t *testing.T) {
	configDir := t.TempDir()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	elsewhere := filepath.Join(t.TempDir(), "elsewhere")

	want := map[string]string{
		"moved":              filepath.Join(configDir, "deps", "lib"),
		"plain":              filepath.Join(configDir, "plain"),
		"homed":              filepath.Join(home, "src"),
		"absolute":           elsewhere,
		"~/named":            filepath.Join(home, "named"),
		elsewhere + "-named": elsewhere + "-named",
	}
	paths := map[string]string{"moved": "deps/lib", "homed": "~/src", "absolute": elsewhere}
	var body strings.Builder
	body.WriteString("repositories:\n")
	for name := range want {
		body.WriteString("  - name: " + name + "\n    url: https://example.invalid/r.git\n    clone_url: https://example.invalid/r.git\n")
		if path := paths[name]; path != "" {
			body.WriteString("    path: " + path + "\n")
		}
	}
	configPath := filepath.Join(configDir, DefaultConfigFile)
	if err := os.WriteFile(configPath, []byte(body.String()), 0o600); err != nil {
		t.Fatal(err)
	}

	status, err := configDirSpecLoader{base: reposynccli.FileSpecLoader{}}.Load(context.Background(), configPath)
	if err != nil {
		t.Fatalf("status Load: %v", err)
	}
	flat, err := FileSpecLoader{}.Load(context.Background(), configPath)
	if err != nil {
		t.Fatalf("sync Load: %v", err)
	}
	synced := map[string]string{}
	for _, action := range createActionsFromFlatConfig(flat.Plan, configDir) {
		synced[action.Repo.Name] = action.Repo.TargetPath
	}
	looked := map[string]string{}
	for _, repo := range status.Plan.Input.Repos {
		looked[repo.Name] = repo.TargetPath
	}
	if !maps.Equal(synced, want) {
		t.Errorf("sync places %v, want %v", synced, want)
	}
	if !maps.Equal(looked, want) {
		t.Errorf("status looks at %v, want %v", looked, want)
	}
}
