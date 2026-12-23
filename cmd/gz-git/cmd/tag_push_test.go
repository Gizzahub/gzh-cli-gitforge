// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package cmd

import (
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gizzahub/gzh-cli-gitforge/pkg/cliutil"
)

// setupTaggedRepo returns a scan root whose repository r1 has the given tags,
// and the bare repository that is its origin.
func setupTaggedRepo(t *testing.T, tags ...string) (parent, remote string) {
	t.Helper()
	parent = setupBulkParent(t)
	remote = filepath.Join(t.TempDir(), "remote.git")
	runGit(t, parent, "init", "--bare", remote)
	repo := filepath.Join(parent, "r1")
	runGit(t, repo, "remote", "add", "origin", remote)
	for _, name := range tags {
		runGit(t, repo, "tag", name)
	}
	return parent, remote
}

func remoteRefs(t *testing.T, remote string) string {
	t.Helper()
	out, err := exec.Command("git", "-C", remote, "for-each-ref", "--format=%(refname)").Output() //nolint:noctx // test helper
	if err != nil {
		t.Fatalf("list refs of %s: %v", remote, err)
	}
	return strings.TrimSpace(string(out))
}

func TestTagPushNamedTagUsesDirectory(t *testing.T) {
	parent, remote := setupTaggedRepo(t, "v1.0.0", "v2.0.0")
	runGit(t, filepath.Join(parent, "r1"), "branch", "v1.0.0")
	runGit(t, filepath.Join(parent, "r1"), "tag", "-a", "-m", "annotated", "v3.0.0")
	runGit(t, filepath.Join(parent, "r1"), "config", "push.followTags", "true")
	here, hereRemote := setupTaggedRepo(t, "v1.0.0")
	t.Chdir(filepath.Join(here, "r1"))

	if out, err := runMachineCommand(t, "tag push --dry-run v1.0.0 DIR", parent, "json", false); err != nil || !strings.Contains(out, "Would push tag v1.0.0") {
		t.Errorf("dry run: error = %v, output:\n%s", err, out)
	}
	if got := remoteRefs(t, remote); got != "" {
		t.Errorf("dry run pushed %q", got)
	}

	if out, err := runMachineCommand(t, "tag push v1.0.0 DIR", parent, "json", false); err != nil {
		t.Fatalf("push: %v\n%s", err, out)
	}
	if got := remoteRefs(t, remote); got != "refs/tags/v1.0.0" {
		t.Errorf("remote of the named directory has %q, want only the named tag", got)
	}
	if got := remoteRefs(t, hereRemote); got != "" {
		t.Errorf("pushed %q from the current repository instead", got)
	}
}

func TestTagPushReportsMissingTag(t *testing.T) {
	for _, tags := range [][]string{nil, {"v1.0.0"}} {
		parent, remote := setupTaggedRepo(t, tags...)
		t.Chdir(parent)
		out, err := runMachineCommand(t, "tag push v9.9.9 DIR", parent, "json", false)
		var exit *cliutil.ExitError
		if !errors.As(err, &exit) || !strings.Contains(out, "Tag v9.9.9 not found") {
			t.Errorf("tags %v: error = %v, want a partial failure naming the tag:\n%s", tags, err, out)
		}
		if got := remoteRefs(t, remote); got != "" {
			t.Errorf("tags %v: pushed %q", tags, got)
		}
	}
}

func TestTagPushRejectsMissingDirectory(t *testing.T) {
	parent, _ := setupTaggedRepo(t, "v1.0.0")
	t.Chdir(parent)
	missing := filepath.Join(parent, "missing")
	for _, line := range []string{"tag push v1.0.0 DIR", "tag push --all DIR"} {
		if _, err := runMachineCommand(t, line, missing, "json", false); err == nil {
			t.Errorf("%q succeeded for a directory that does not exist", line)
		}
	}
}

func TestTagPushRejectsExtraArguments(t *testing.T) {
	parent, remote := setupTaggedRepo(t, "v1.0.0")
	t.Chdir(filepath.Join(parent, "r1"))
	for _, line := range []string{"tag push --all v1.0.0 DIR", "tag push v1.0.0 DIR extra"} {
		if _, err := runMachineCommand(t, line, parent, "json", false); err == nil {
			t.Errorf("%q succeeded; want an error", line)
		}
		if got := remoteRefs(t, remote); got != "" {
			t.Errorf("%q pushed %q", line, got)
		}
	}
}
