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

// A config workspace nested in another one is synced with the rest. One that
// holds no config fails the command, after everything else was synced.
func TestSyncReachesNestedConfigWorkspace(t *testing.T) {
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
	declared := strings.Replace(nested, "    path:", "    type: config\n    path:", 1)

	for _, tc := range []struct {
		name    string
		kids    string // what the config workspace kids declares besides a repository
		subRepo bool   // kids/sub is a clone rather than a plain directory
		missing bool   // kids/sub holds no config
		args    []string
		dryRun  bool
		deep    bool // the repository of kids/sub is synced
	}{
		{name: "not nested"},
		{name: "sync", kids: nested, deep: true},
		{name: "recursive sync", kids: nested, args: []string{"--recurse-workspaces"}, deep: true},
		{name: "machine output", kids: nested, args: []string{"--format", "json"}, deep: true},
		{name: "dry run", kids: nested, args: []string{"--dry-run"}, dryRun: true},
		{name: "recursive sync reaching it", kids: nestedRepo, subRepo: true, args: []string{"--recurse-workspaces"}, deep: true},
		{name: "sync of it as a repository", kids: nestedRepo, subRepo: true, deep: true},
		{name: "missing config", kids: declared, missing: true},
		{name: "missing config, recursive sync", kids: declared, missing: true, args: []string{"--recurse-workspaces"}},
		{name: "missing config, machine output", kids: declared, missing: true, args: []string{"--format", "json"}},
		{name: "missing config, dry run", kids: declared, missing: true, args: []string{"--dry-run"}, dryRun: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			subDir := filepath.Join(root, "kids", "sub")
			writeSyncKindConfig(t, root, "strategy: pull\nworkspaces:\n"+repo("good", good)+configWorkspace("kids", "kids"))
			writeSyncKindConfig(t, filepath.Join(root, "kids"), "strategy: pull\nworkspaces:\n"+repo("own", good)+tc.kids)
			switch {
			case tc.subRepo:
				if output, err := exec.CommandContext(t.Context(), "git", "clone", "-q", sub, subDir).CombinedOutput(); err != nil {
					t.Fatalf("clone: %v\n%s", err, output)
				}
			case !tc.missing:
				writeSyncKindConfig(t, subDir, "strategy: pull\nworkspaces:\n"+repo("deep", good))
			}

			output, err := runSyncForExit(t, root, tc.args...)

			if !tc.missing && err != nil {
				t.Errorf("sync: %v\n%s", err, output)
			}
			if tc.missing {
				for _, want := range []string{"has no config", filepath.Join("kids", "sub")} {
					if err == nil || !strings.Contains(err.Error(), want) {
						t.Errorf("sync error = %v, want it to contain %q\n%s", err, want, output)
					}
				}
			}
			for path, want := range map[string]bool{
				"good":          !tc.dryRun,
				"kids/own":      !tc.dryRun,
				"kids/sub/deep": tc.deep,
			} {
				_, statErr := os.Stat(filepath.Join(root, filepath.FromSlash(path), ".git"))
				if cloned := statErr == nil; cloned != want {
					t.Errorf("%s cloned = %v, want %v\n%s", path, cloned, want, output)
				}
			}
		})
	}
}

// The config workspaces of a repository are part of a recursive sync only, and
// one of them that holds no config fails it.
func TestRecursiveSyncReadsConfigWorkspaceOfChild(t *testing.T) {
	child := originWithConfig(t, "strategy: pull\nworkspaces:\n  kids:\n    type: config\n    path: kids\n    sync:\n      recursive: true\n")
	root := t.TempDir()
	writeSyncKindConfig(t, root, fmt.Sprintf("strategy: pull\nworkspaces:\n  dev:\n    path: dev\n    url: %q\n", child))
	if output, err := exec.CommandContext(t.Context(), "git", "clone", "-q", child, filepath.Join(root, "dev")).CombinedOutput(); err != nil {
		t.Fatalf("clone: %v\n%s", err, output)
	}

	if output, err := runSyncForExit(t, root); err != nil {
		t.Errorf("sync that never reads the child: %v\n%s", err, output)
	}
	want := filepath.Join("dev", "kids")
	if output, err := runSyncForExit(t, root, "--recurse-workspaces"); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("recursive sync error = %v, want it to name %q\n%s", err, want, output)
	}

	writeSyncKindConfig(t, filepath.Join(root, "dev", "kids"), "repositories: []\n")
	if output, err := runSyncForExit(t, root, "--recurse-workspaces"); err != nil {
		t.Errorf("recursive sync with the config in place: %v\n%s", err, output)
	}
}

// The path may come from a cloned config, so it must not reach the terminal as
// it is.
func TestMissingConfigErrorEscapesPath(t *testing.T) {
	for _, name := range []string{"a\nb", "a\x1b[2Jb", "a\u202eb", "a\xffb"} {
		err := errMissingConfigs([]string{filepath.Join("w", name)})
		if err == nil || strings.Contains(err.Error(), name) || strings.ContainsAny(err.Error(), "\n\x1b\u202e") {
			t.Errorf("%q: error = %q, want the name escaped", name, err)
		}
	}
	if err := errMissingConfigs(nil); err != nil {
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
