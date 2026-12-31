// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package reposynccli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/gizzahub/gzh-cli-gitforge/pkg/fetchblock"
)

// The TUI itself needs a terminal, so this checks what the status command hands
// to the health check: without a history, every repository is fetched.
func TestBlockFetchIsNotReusedByTUI(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("AppData", filepath.Join(home, "AppData"))

	block, err := fetchblock.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = block.End() })
	name, id, _ := strings.Cut(block.Env(), "=")
	t.Setenv(name, id)

	repo := t.TempDir()
	if err := block.RecordFetch(repo, time.Now()); err != nil {
		t.Fatal(err)
	}

	history := statusFetchHistory(&StatusOptions{})
	if history == nil {
		t.Fatal("text output got no history inside a block")
	}
	if _, ok := history.FetchedAt(repo); !ok {
		t.Fatal("text output does not see the recorded fetch")
	}
	if got := statusFetchHistory(&StatusOptions{UseTUI: true}); got != nil {
		t.Errorf("--tui got a history: %v", got)
	}
}

func runStatusJSON(t *testing.T, opts StatusOptions) ([]string, error) {
	t.Helper()
	opts.Format, opts.SkipFetch, opts.Parallel = "json", true, 1

	var out bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	cmd.SetOut(&out)
	if err := RunStatus(cmd, &opts, FileSpecLoader{}); err != nil {
		return nil, err
	}
	var report struct {
		Results []struct {
			Path string `json:"path"`
		} `json:"results"`
	}
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("decode %q: %v", out.String(), err)
	}
	paths := []string{}
	for _, result := range report.Results {
		paths = append(paths, result.Path)
	}
	slices.Sort(paths)
	return paths, nil
}

func TestRunStatusScansPath(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	shallow, deep := filepath.Join(root, "a"), filepath.Join(root, "group", "b")
	for _, dir := range []string{shallow, deep} {
		cmd := exec.CommandContext(context.Background(), "git", "init", dir) // #nosec G204 -- test fixture.
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git init: %v\n%s", err, out)
		}
	}
	empty := filepath.Join(root, "empty")
	if err := os.Mkdir(empty, 0o750); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	for _, tt := range []struct {
		name  string
		path  string
		depth int
		want  []string
	}{
		{"depth 1", root, 1, []string{shallow}},
		{"depth 2", root, 2, []string{shallow, deep}},
		{"the path is a repository", deep, 1, []string{deep}},
		{"no repositories", empty, 1, []string{}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := runStatusJSON(t, StatusOptions{Path: tt.path, ScanDepth: tt.depth})
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("paths = %q, want %q", got, tt.want)
			}
		})
	}

	// Without --config, --path and a config file, the current directory is scanned.
	t.Run("current directory", func(t *testing.T) {
		t.Chdir(root)
		got, err := runStatusJSON(t, StatusOptions{ScanDepth: 1})
		if err != nil {
			t.Fatal(err)
		}
		if want := []string{shallow}; !slices.Equal(got, want) {
			t.Errorf("paths = %q, want %q", got, want)
		}
	})

	for _, tt := range []struct {
		name    string
		path    string
		depth   int
		wantErr string
	}{
		{"missing directory", filepath.Join(root, "missing"), 1, "missing"},
		{"not a directory", file, 1, "file"},
		{"depth 0", root, 0, "--scan-depth"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := runStatusJSON(t, StatusOptions{Path: tt.path, ScanDepth: tt.depth})
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("paths = %q, error = %v; want an error about %q", got, err, tt.wantErr)
			}
		})
	}
}
