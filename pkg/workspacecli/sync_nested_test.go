// Copyright (c) 2027 Gizzahub
// SPDX-License-Identifier: MIT

package workspacecli

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Only the config workspaces of the root are planned. One nested deeper must
// fail the command unless the recursion reached it as a repository, and is
// never synced on its own.
func TestSyncReportsNestedConfigWorkspace(t *testing.T) {
	repo := func(name, url string) string {
		return fmt.Sprintf("  %s:\n    path: %s\n    url: %q\n", name, name, url)
	}
	configWorkspace := func(name, path string) string {
		return fmt.Sprintf("  %s:\n    path: %s\n    sync:\n      recursive: true\n", name, path)
	}
	good := originWithConfig(t, "")
	sub := originWithConfig(t, "strategy: pull\nworkspaces:\n"+repo("deep", good))
	nested := configWorkspace("sub", "sub")
	nestedRepo := repo("sub", sub) + configWorkspace("again", "sub")

	for _, tc := range []struct {
		name    string
		kids    string // what the config workspace kids declares besides a repository
		subRepo bool   // kids/sub is a clone rather than a plain directory
		args    []string
		dryRun  bool
		wantErr bool
	}{
		{name: "not nested"},
		{name: "sync", kids: nested, wantErr: true},
		{name: "recursive sync", kids: nested, args: []string{"--recurse-workspaces"}, wantErr: true},
		{name: "machine output", kids: nested, args: []string{"--format", "json"}, wantErr: true},
		{name: "dry run", kids: nested, args: []string{"--dry-run"}, dryRun: true, wantErr: true},
		{name: "recursive sync reaching it", kids: nestedRepo, subRepo: true, args: []string{"--recurse-workspaces"}},
		{name: "sync of it as a repository", kids: nestedRepo, subRepo: true, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			subDir := filepath.Join(root, "kids", "sub")
			writeSyncKindConfig(t, root, "strategy: pull\nworkspaces:\n"+repo("good", good)+configWorkspace("kids", "kids"))
			writeSyncKindConfig(t, filepath.Join(root, "kids"), "strategy: pull\nworkspaces:\n"+repo("own", good)+tc.kids)
			if tc.subRepo {
				if output, err := exec.CommandContext(t.Context(), "git", "clone", "-q", sub, subDir).CombinedOutput(); err != nil {
					t.Fatalf("clone: %v\n%s", err, output)
				}
			} else {
				writeSyncKindConfig(t, subDir, "strategy: pull\nworkspaces:\n"+repo("deep", good))
			}

			output, err := runSyncForExit(t, root, tc.args...)

			if !tc.wantErr && err != nil {
				t.Errorf("sync: %v\n%s", err, output)
			}
			if tc.wantErr {
				for _, want := range []string{"nested config workspace", filepath.Join("kids", "sub")} {
					if err == nil || !strings.Contains(err.Error(), want) {
						t.Errorf("sync error = %v, want it to contain %q\n%s", err, want, output)
					}
				}
			}
			for path, want := range map[string]bool{
				"good":          !tc.dryRun,
				"kids/own":      !tc.dryRun,
				"kids/sub/deep": tc.subRepo && !tc.wantErr,
			} {
				_, statErr := os.Stat(filepath.Join(root, filepath.FromSlash(path), ".git"))
				if cloned := statErr == nil; cloned != want {
					t.Errorf("%s cloned = %v, want %v\n%s", path, cloned, want, output)
				}
			}
		})
	}
}

// A config that the recursion finds in a repository is planned like the root's,
// but without its config workspaces.
func TestRecursiveSyncReportsConfigWorkspaceOfChild(t *testing.T) {
	child := originWithConfig(t, "strategy: pull\nworkspaces:\n  kids:\n    path: kids\n    sync:\n      recursive: true\n")
	root := t.TempDir()
	writeSyncKindConfig(t, root, fmt.Sprintf("strategy: pull\nworkspaces:\n  dev:\n    path: dev\n    url: %q\n", child))
	if output, err := exec.CommandContext(t.Context(), "git", "clone", "-q", child, filepath.Join(root, "dev")).CombinedOutput(); err != nil {
		t.Fatalf("clone: %v\n%s", err, output)
	}
	writeSyncKindConfig(t, filepath.Join(root, "dev", "kids"), "repositories: []\n")

	if output, err := runSyncForExit(t, root); err != nil {
		t.Errorf("sync that never reads the child: %v\n%s", err, output)
	}
	want := filepath.Join("dev", "kids")
	if output, err := runSyncForExit(t, root, "--recurse-workspaces"); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("recursive sync error = %v, want it to name %q\n%s", err, want, output)
	}
}

// The path may come from a cloned config: pasting the command must not run any
// part of it in any shell, so an unusual name is reported without a command.
func TestUnsyncedConfigCommandIsSafeToPaste(t *testing.T) {
	for _, name := range []string{"sub", "my repos", "한글-1_a.b"} {
		dir := filepath.Join(t.TempDir(), name)
		want := `run: gz-git workspace sync -c "` + filepath.Join(dir, DefaultConfigFile) + `"`
		if err := errUnsyncedConfigs([]string{dir}); err == nil || !strings.HasSuffix(err.Error(), want) {
			t.Errorf("error = %v, want it to end with %s", err, want)
		}
	}
	for _, name := range []string{"$(x)", "$HOME", `a\\b`, "`x`", "a'b", `a"b`, "a&b", "a;b", "a|b", "%x%", "a!b", "a\nb", "a\x1b[2Jb", "a\u202eb", "a\xffb"} {
		err := errUnsyncedConfigs([]string{filepath.Join("w", name)})
		if err == nil || strings.Contains(err.Error(), "run:") || strings.ContainsAny(err.Error(), "\n\x1b") {
			t.Errorf("%q: error = %q, want the name escaped and no command", name, err)
		}
	}
	if err := errUnsyncedConfigs(nil); err != nil {
		t.Errorf("no directories: %v", err)
	}
}

// runSyncForExit runs workspace sync on the config in root and returns its
// output and the error that decides its exit code.
func runSyncForExit(t *testing.T, root string, args ...string) (string, error) {
	t.Helper()
	t.Chdir(root)
	cmd := CommandFactory{}.newSyncCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(append([]string{"--config", filepath.Join(root, DefaultConfigFile)}, args...))
	err := cmd.Execute()
	return out.String(), err
}
