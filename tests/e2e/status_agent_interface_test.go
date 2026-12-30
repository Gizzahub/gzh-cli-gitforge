// Copyright (c) 2025 Gizzahub
// SPDX-License-Identifier: MIT

package e2e

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// TestStatusAgentInterfaceProcess runs the real binary the way an agent does and
// checks the contract in docs/commands/agent-interface.md. A statement about the
// command belongs in that document only with a case here.
func TestStatusAgentInterfaceProcess(t *testing.T) {
	bin := findOrBuildBinary(t)
	home := t.TempDir()
	// An inherited GIT_DIR, as in a Git hook, would send the fixture commands to
	// the developer's repository, so no GIT_* variable reaches a child.
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "GIT_") })
	env = append(env,
		"HOME="+home, "XDG_CONFIG_HOME="+filepath.Join(home, ".config"),
		"GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@example.com")
	git := func(dir string, args ...string) error {
		// Detached maintenance can outlive the test and break TempDir cleanup.
		c := exec.CommandContext(t.Context(), "git", append([]string{"-c", "maintenance.auto=false", "-c", "gc.auto=0"}, args...)...)
		c.Dir, c.Env = dir, env
		return c.Run()
	}
	mustGit := func(dir string, args ...string) {
		t.Helper()
		if err := git(dir, args...); err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
	}
	commitFile := func(dir, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "f"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		mustGit(dir, "add", "f")
		mustGit(dir, "commit", "-m", content)
	}
	status := func(t *testing.T, args ...string) (stdout, stderr string, code int) {
		t.Helper()
		var o, e bytes.Buffer
		c := exec.CommandContext(t.Context(), bin, append([]string{"status", "--skip-fetch"}, args...)...)
		c.Dir, c.Env, c.Stdout, c.Stderr = home, env, &o, &e
		var exit *exec.ExitError
		if err := c.Run(); errors.As(err, &exit) {
			code = exit.ExitCode()
		} else if err != nil {
			t.Fatalf("gz-git status %v: %v", args, err)
		}
		return o.String(), e.String(), code
	}

	empty := t.TempDir()
	healthy := t.TempDir()
	mustGit(healthy, "init", "-b", "main", "ok")
	commitFile(filepath.Join(healthy, "ok"), "base")

	// One healthy repository and one with an unresolved merge.
	partial := t.TempDir()
	mustGit(partial, "init", "-b", "main", "ok")
	commitFile(filepath.Join(partial, "ok"), "base")
	mustGit(partial, "init", "-b", "main", "conflict")
	conflict := filepath.Join(partial, "conflict")
	commitFile(conflict, "base")
	mustGit(conflict, "switch", "-c", "other")
	commitFile(conflict, "theirs")
	mustGit(conflict, "switch", "main")
	commitFile(conflict, "ours")
	if err := git(conflict, "merge", "other"); err == nil {
		t.Fatal("merge must stop on a conflict")
	}

	// A partial clone whose HEAD blob is missing and whose index makes status want
	// it for rename detection. A lazy fetch would download it from the source.
	lazy := t.TempDir()
	source := filepath.Join(t.TempDir(), "source")
	mustGit(lazy, "init", "-b", "main", source)
	content := strings.Repeat("line\n", 200)
	commitFile(source, content)
	mustGit(source, "config", "uploadpack.allowFilter", "true")
	mustGit(source, "config", "uploadpack.allowAnySHA1InWant", "true")
	mustGit(lazy, "clone", "--no-checkout", "--filter=blob:none", "file://"+filepath.ToSlash(source), "clone")
	clone := filepath.Join(lazy, "clone")
	if err := os.WriteFile(filepath.Join(clone, "g"), []byte(content+"more\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mustGit(clone, "read-tree", "HEAD")
	mustGit(clone, "rm", "--cached", "f")
	mustGit(clone, "add", "g")

	// A clone one commit behind its last fetch, whose source has moved on since. A
	// fetch would move its remote-tracking ref.
	upstream := filepath.Join(t.TempDir(), "upstream")
	mustGit(home, "init", "-b", "main", upstream)
	commitFile(upstream, "one")
	commitFile(upstream, "two")
	behind, dirty := t.TempDir(), t.TempDir()
	for _, dir := range []string{behind, dirty} {
		mustGit(dir, "clone", upstream, "clone")
		mustGit(filepath.Join(dir, "clone"), "reset", "--hard", "HEAD~1")
	}
	commitFile(upstream, "three")
	if err := os.WriteFile(filepath.Join(dirty, "clone", "f"), []byte("edited"), 0o600); err != nil {
		t.Fatal(err)
	}
	refs := func() string {
		t.Helper()
		c := exec.CommandContext(t.Context(), "git", "for-each-ref")
		c.Dir, c.Env = filepath.Join(behind, "clone"), env
		out, err := c.Output()
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	refsBefore := refs()

	// Two direct children, one grandchild, and one repository in a skipped directory.
	nested := t.TempDir()
	for _, dir := range []string{"a", "b", "sub/deep", "build"} {
		mustGit(nested, "init", "-b", "main", dir)
		commitFile(filepath.Join(nested, filepath.FromSlash(dir)), "base")
	}
	configured := t.TempDir()
	for _, dir := range []string{"a", "b"} {
		mustGit(configured, "init", "-b", "main", dir)
		commitFile(filepath.Join(configured, dir), "base")
	}
	config := "version: 1\ndefaults:\n  scan:\n    exclude: [\"^b$\"]\n"
	if err := os.WriteFile(filepath.Join(configured, ".gz-git.yaml"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}

	type report struct {
		Total   int `json:"total_repositories"`
		Summary struct {
			Healthy     int `json:"healthy"`
			Warning     int `json:"warning"`
			Error       int `json:"error"`
			Unreachable int `json:"unreachable"`
			Total       int `json:"total"`
		} `json:"summary"`
		Repositories []struct {
			Path          string `json:"path"`
			NetworkStatus string `json:"network_status"`
		} `json:"repositories"`
	}
	jsonCases := []struct {
		name                           string
		args                           []string
		code, healthy, warning, failed int
	}{
		{"empty", []string{empty}, 0, 0, 0, 0},
		{"healthy", []string{healthy}, 0, 1, 0, 0},
		{"verbose keeps stdout clean", []string{"--verbose", healthy}, 0, 1, 0, 0},
		{"quiet keeps the result", []string{"--quiet", healthy}, 0, 1, 0, 0},
		{"behind is a warning", []string{behind}, 0, 0, 1, 0},
		{"behind with uncommitted changes", []string{dirty}, 2, 0, 0, 1},
		{"partial failure", []string{partial}, 2, 1, 0, 1},
		{"missing object is not fetched", []string{lazy}, 2, 0, 0, 1},
		{"direct children only", []string{nested}, 0, 2, 0, 0},
		{"deeper scan", []string{"--scan-depth", "2", nested}, 0, 3, 0, 0},
		{"configured exclusion", []string{configured}, 0, 1, 0, 0},
	}
	for _, tc := range jsonCases {
		t.Run("json "+tc.name, func(t *testing.T) {
			stdout, stderr, code := status(t, append([]string{"--format", "json"}, tc.args...)...)
			if code != tc.code {
				t.Fatalf("exit code = %d, want %d; stderr %q", code, tc.code, stderr)
			}
			var got report
			if err := json.Unmarshal([]byte(stdout), &got); err != nil {
				t.Fatalf("stdout is not one JSON document: %v\n%s", err, stdout)
			}
			total := tc.healthy + tc.warning + tc.failed
			if got.Total != total || got.Summary.Total != total || got.Repositories == nil || len(got.Repositories) != total ||
				got.Summary.Healthy != tc.healthy || got.Summary.Warning != tc.warning ||
				got.Summary.Error != tc.failed || got.Summary.Unreachable != 0 {
				t.Errorf("unexpected report: %s", stdout)
			}
			for _, r := range got.Repositories {
				if !filepath.IsAbs(r.Path) || r.NetworkStatus != "ok" {
					t.Errorf("path %q, network_status %q; want an absolute path and ok", r.Path, r.NetworkStatus)
				}
			}
		})
	}
	if after := refs(); after != refsBefore {
		t.Errorf("status changed refs:\n%s\nwant:\n%s", after, refsBefore)
	}

	for _, tc := range jsonCases {
		t.Run("llm "+tc.name, func(t *testing.T) {
			stdout, stderr, code := status(t, append([]string{"--llm"}, tc.args...)...)
			if code != tc.code || strings.Count(stdout, "\n") != 1 {
				t.Fatalf("exit code = %d, want %d; stdout %q stderr %q", code, tc.code, stdout, stderr)
			}
			var got report
			if err := json.Unmarshal([]byte(stdout), &got); err != nil {
				t.Fatal(err)
			}
			if got.Summary.Error != tc.failed || got.Summary.Healthy != tc.healthy ||
				got.Summary.Warning != tc.warning || got.Total != len(got.Repositories) {
				t.Errorf("incomplete summary: %s", stdout)
			}
			for _, repo := range got.Repositories {
				if !filepath.IsAbs(repo.Path) || repo.NetworkStatus != "" {
					t.Errorf("unexpected summary row: %+v", repo)
				}
			}
		})
	}
	for _, mode := range []struct {
		flags            []string
		compact, summary bool
	}{
		{[]string{"--json"}, false, false},
		{[]string{"--json", "--compact"}, true, false},
		{[]string{"--summary"}, false, true},
		{[]string{"--llm"}, true, true},
		{[]string{"--llm", "--json"}, false, false},
		{[]string{"--llm", "--full"}, true, false},
		{[]string{"--llm", "--pretty"}, false, true},
	} {
		stdout, stderr, code := status(t, append(mode.flags, healthy)...)
		var got report
		if err := json.Unmarshal([]byte(stdout), &got); err != nil || code != 0 || len(got.Repositories) != 1 {
			t.Fatalf("%v: %q, %q, exit %d, err %v", mode.flags, stdout, stderr, code, err)
		}
		if (strings.Count(stdout, "\n") == 1) != mode.compact || (got.Repositories[0].NetworkStatus == "") != mode.summary {
			t.Errorf("%v: unexpected result %q", mode.flags, stdout)
		}
	}

	file := filepath.Join(empty, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	failures := map[string][]string{
		"missing directory":  {"--format", "json", filepath.Join(empty, "missing")},
		"regular file":       {"--format", "json", file},
		"unknown format":     {"--format", "bogus", empty},
		"conflicting format": {"--json", "-o", "text", healthy},
		"conflicting layout": {"--compact", "--pretty", healthy},
		"verbose bad regex":  {"--format", "json", "--verbose", "--include", "[", healthy},
	}
	// Root and Windows ignore the mode bits, so the case cannot be set up there.
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		unreadable := filepath.Join(t.TempDir(), "unreadable")
		if err := os.Mkdir(unreadable, 0o000); err != nil {
			t.Fatal(err)
		}
		failures["unreadable directory"] = []string{"--format", "json", unreadable}
	}
	for name, args := range failures {
		t.Run(name, func(t *testing.T) {
			stdout, stderr, code := status(t, args...)
			if code != 1 || stdout != "" || stderr == "" {
				t.Errorf("code %d, stdout %q, stderr %q; want 1, empty, a cause", code, stdout, stderr)
			}
		})
	}
}
