// Copyright (c) 2027 Gizzahub
// SPDX-License-Identifier: MIT

package workspacecli

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/gizzahub/gzh-cli-gitforge/pkg/config"
)

// A failure below the root config must fail the command, as scripts and CI see
// nothing but the exit code, and must not keep the other repositories from
// being synced.
func TestRecursiveSyncReportsChildFailure(t *testing.T) {
	workspace := func(name, url string) string {
		return fmt.Sprintf("  %s:\n    path: %s\n    url: %q\n", name, name, url)
	}
	good := originWithConfig(t, "")
	missing := filepath.Join(t.TempDir(), "missing.git")
	partial := "strategy: pull\nworkspaces:\n" + workspace("broken", missing) + workspace("good", good)

	for _, tc := range []struct {
		name    string
		a       string   // the config in child workspace a
		args    []string // extra arguments of the sync
		cloned  []string // repositories that must exist afterwards
		wantErr []string // parts of the error, none when the sync succeeds
	}{
		{
			name:   "nothing fails",
			a:      "strategy: pull\nworkspaces:\n" + workspace("good", good),
			cloned: []string{"a/good"},
		},
		{
			name:    "repository of a child",
			a:       partial,
			cloned:  []string{"a/good"},
			wantErr: []string{"child workspace", "1 of 2 repositories failed to sync"},
		},
		{
			name:    "repository of a grandchild",
			a:       "strategy: pull\nworkspaces:\n" + workspace("deep", originWithConfig(t, partial)),
			cloned:  []string{"a/deep/good"},
			wantErr: []string{"child workspace", filepath.Join("a", "deep"), "1 of 2 repositories failed to sync"},
		},
		{
			name:    "config that does not load",
			a:       "strategy: no-such-strategy\nrepositories:\n  - name: good\n    url: " + good + "\n",
			wantErr: []string{"child workspace", "Failed to load config", "no-such-strategy"},
		},
		{
			name:    "workspaces behind a missing parent",
			a:       "strategy: pull\nparent: ../missing.yaml\nworkspaces:\n" + workspace("good", good),
			wantErr: []string{"child workspace", "failed to load parent config", "missing.yaml"},
		},
		{
			name:   "config below the depth limit",
			a:      "strategy: pull\nworkspaces:\n" + workspace("deep", originWithConfig(t, partial)),
			args:   []string{"--recursive-depth", "1"},
			cloned: []string{"a/deep"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, DefaultConfigFile)
			b := originWithConfig(t, "strategy: pull\nworkspaces:\n"+workspace("good", good))
			writeStrategyConfig(t, path, "strategy: pull\nworkspaces:\n"+workspace("a", originWithConfig(t, tc.a))+workspace("b", b))
			t.Chdir(root)

			cmd := CommandFactory{}.newSyncCmd()
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&out)
			cmd.SetArgs(append([]string{"--config", path, "--recurse-workspaces"}, tc.args...))
			err := cmd.Execute()

			if len(tc.wantErr) == 0 && err != nil {
				t.Errorf("sync: %v\n%s", err, out.String())
			}
			for _, want := range tc.wantErr {
				if err == nil || !strings.Contains(err.Error(), want) {
					t.Errorf("sync error = %v, want it to contain %q\n%s", err, want, out.String())
				}
			}
			for _, repo := range append([]string{"a", "b", "b/good"}, tc.cloned...) {
				if _, statErr := os.Stat(filepath.Join(root, filepath.FromSlash(repo), ".git")); statErr != nil {
					t.Errorf("%s was not synced: %v\n%s", repo, statErr, out.String())
				}
			}
		})
	}
}

// The config of a recursive config workspace is planned with the root's, which
// loads it only when the entry says type: config. An inferred one that is
// refused must fail the command too, after the other repositories were synced.
func TestSyncReportsRefusedConfigWorkspace(t *testing.T) {
	good := originWithConfig(t, "")
	workspace := fmt.Sprintf("workspaces:\n  good:\n    path: good\n    url: %q\n", good)
	for _, kids := range []struct {
		name, config string
		wantErr      error
	}{
		{
			name:    "type conflict",
			config:  "workspaces:\n  bad:\n    type: git\n    source:\n      provider: gitlab\n      org: example\n      baseURL: http://127.0.0.1:1\n",
			wantErr: config.ErrWorkspaceTypeConflict,
		},
		{name: "missing parent", config: "strategy: pull\nparent: ../missing.yaml\n" + workspace, wantErr: os.ErrNotExist},
	} {
		for _, tc := range []struct {
			name   string
			args   []string
			cloned bool
		}{
			{name: "sync", cloned: true},
			{name: "recursive sync", args: []string{"--recurse-workspaces"}, cloned: true},
			{name: "machine output", args: []string{"--format", "json"}, cloned: true},
			{name: "dry run", args: []string{"--dry-run"}},
		} {
			t.Run(kids.name+"/"+tc.name, func(t *testing.T) {
				root := t.TempDir()
				writeSyncKindConfig(t, root, "strategy: pull\n"+workspace+"  kids:\n    path: kids\n    sync:\n      recursive: true\n")
				writeSyncKindConfig(t, filepath.Join(root, "kids"), kids.config)

				output, err := runSyncForExit(t, root, tc.args...)
				if !errors.Is(err, kids.wantErr) || !strings.Contains(fmt.Sprint(err), "child workspace 'kids'") {
					t.Errorf("sync error = %v, want %v of kids\n%s", err, kids.wantErr, output)
				}
				_, statErr := os.Stat(filepath.Join(root, "good", ".git"))
				if cloned := statErr == nil; cloned != tc.cloned {
					t.Errorf("good cloned = %v, want %v\n%s", cloned, tc.cloned, output)
				}
			})
		}
	}
}

// What the root config names but sync cannot read leaves workspaces out of the
// plan. The command must fail, after the root's own repositories were synced.
func TestSyncReportsUnreadableRootTree(t *testing.T) {
	good := originWithConfig(t, "")
	workspace := fmt.Sprintf("workspaces:\n  other:\n    path: other\n    url: %q\n", good)
	for _, root := range []struct {
		name, config, child, wantErr string
	}{
		{name: "missing parent", config: "parent: ./missing.yaml\n" + workspace, wantErr: "missing.yaml"},
		{
			name:    "malformed child config",
			config:  workspace + "  kids:\n    type: config\n    path: kids\n    sync:\n      recursive: true\n",
			child:   "workspaces: [\n",
			wantErr: "kids",
		},
	} {
		for _, tc := range []struct {
			name         string
			repositories bool // the root also lists a repository itself
			args         []string
			cloned       bool
		}{
			{name: "sync", repositories: true, cloned: true},
			{name: "recursive sync", repositories: true, args: []string{"--recurse-workspaces"}, cloned: true},
			{name: "machine output", repositories: true, args: []string{"--format", "json"}, cloned: true},
			{name: "dry run", repositories: true, args: []string{"--dry-run"}},
			{name: "nothing left to sync"},
			{name: "nothing left to sync, machine output", args: []string{"--format", "json"}},
		} {
			t.Run(root.name+"/"+tc.name, func(t *testing.T) {
				dir := t.TempDir()
				body := "strategy: pull\n" + root.config
				if tc.repositories {
					body += fmt.Sprintf("repositories:\n  - name: good\n    url: %q\n    path: good\n", good)
				}
				writeSyncKindConfig(t, dir, body)
				if root.child != "" {
					writeSyncKindConfig(t, filepath.Join(dir, "kids"), root.child)
				}

				output, err := runSyncForExit(t, dir, tc.args...)
				if err == nil || !strings.Contains(err.Error(), root.wantErr) {
					t.Errorf("sync error = %v, want it to contain %q\n%s", err, root.wantErr, output)
				}
				// Machine output drops the planners' messages; the error says it.
				machine := slices.Contains(tc.args, "json")
				if warned := strings.Contains(output, "Config warning"); warned == machine {
					t.Errorf("warned about the config = %v, want %v\n%s", warned, !machine, output)
				}
				_, statErr := os.Stat(filepath.Join(dir, "good", ".git"))
				if cloned := statErr == nil; cloned != tc.cloned {
					t.Errorf("good cloned = %v, want %v\n%s", cloned, tc.cloned, output)
				}
			})
		}
	}
}

// Without a workspaces list sync looks for workspaces in the directory. Not
// being able to list it must not look like finding none.
func TestSyncReportsUnlistableRootDirectory(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("directory permissions do not bind this user")
	}
	dir := t.TempDir()
	writeSyncKindConfig(t, dir, "strategy: pull\nrepositories:\n  - name: good\n    url: https://example.invalid/good.git\n    path: good\n")
	if err := os.Chmod(dir, 0o300); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) }) //nolint:gosec // lets TempDir remove it.

	output, err := runSyncForExit(t, dir, "--dry-run")
	if !errors.Is(err, os.ErrPermission) {
		t.Errorf("sync error = %v, want %v\n%s", err, os.ErrPermission, output)
	}
	if !strings.Contains(output, "Config warning") || !strings.Contains(output, "good") {
		t.Errorf("output lacks the warning or the listed repository:\n%s", output)
	}
}
