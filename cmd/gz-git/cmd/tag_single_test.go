// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package cmd

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func localTags(t *testing.T, repo string) string {
	t.Helper()
	out, err := exec.Command("git", "-C", repo, "tag", "--list").Output() //nolint:noctx // test helper
	if err != nil {
		t.Fatalf("list tags of %s: %v", repo, err)
	}
	return strings.Join(strings.Fields(string(out)), " ")
}

// Without a directory the tag commands act on the current repository, and a dry
// run must change nothing there.
func TestTagDryRunOnCurrentRepository(t *testing.T) {
	parent, remote := setupTaggedRepo(t, "v1.0.0", "v1.1.0")
	repo := filepath.Join(parent, "r1")
	t.Chdir(repo)
	for line, want := range map[string]string{
		"tag create v2.0.0 --dry-run":         "Would create tag v2.0.0",
		"tag create v1.0.0 --force --dry-run": "Would create tag v1.0.0",
		"tag push v1.0.0 --dry-run":           "Would push tag v1.0.0",
		"tag push --all --dry-run":            "Would push 2 tag(s)",
		"tag push --all --dry-run --quiet":    "Would push 2 tag(s)",
	} {
		out, err := runMachineCommand(t, line, "", "", false)
		if err != nil || strings.TrimSpace(out) != want {
			t.Errorf("%q: error = %v, output = %q, want %q", line, err, out, want)
		}
	}
	if got := localTags(t, repo); got != "v1.0.0 v1.1.0" {
		t.Errorf("dry runs left tags %q", got)
	}
	if got := remoteRefs(t, remote); got != "" {
		t.Errorf("dry runs pushed %q", got)
	}
}

// A dry run checks the name and whether the tag exists, as the real run does.
func TestTagDryRunChecksTheTag(t *testing.T) {
	parent, _ := setupTaggedRepo(t, "v1.0.0")
	t.Chdir(filepath.Join(parent, "r1"))
	for _, line := range []string{"tag create v1.0.0", "tag push v9.9.9", "tag push v1.0.0:refs/heads/x", "tag create a..b"} {
		for _, suffix := range []string{"", " --dry-run"} {
			if out, err := runMachineCommand(t, line+suffix, "", "", false); err == nil {
				t.Errorf("%q succeeded; want an error:\n%s", line+suffix, out)
			}
		}
	}
}

func TestTagPushNeverSendsABranch(t *testing.T) {
	parent, remote := setupTaggedRepo(t, "both", "other")
	repo := filepath.Join(parent, "r1")
	runGit(t, repo, "branch", "both")
	runGit(t, repo, "branch", "only-branch")
	runGit(t, repo, "tag", "-a", "-m", "annotated", "annotated")
	runGit(t, repo, "config", "push.followTags", "true")
	t.Chdir(repo)

	if out, err := runMachineCommand(t, "tag push only-branch", "", "", false); err == nil {
		t.Errorf("pushing a branch name succeeded:\n%s", out)
	}
	if got := remoteRefs(t, remote); got != "" {
		t.Errorf("a branch name pushed %q", got)
	}
	if out, err := runMachineCommand(t, "tag push both", "", "", false); err != nil {
		t.Fatalf("push: %v\n%s", err, out)
	}
	if got := remoteRefs(t, remote); got != "refs/tags/both" {
		t.Errorf("remote has %q, want only the named tag", got)
	}
}

// Git resolves more than tags under refs/tags/NAME: a branch with that very
// name, what git describe prints, and another case on some file systems. None
// of them is a tag.
func TestTagNamesAreExact(t *testing.T) {
	parent, remote := setupTaggedRepo(t, "v1.0.0")
	repo := filepath.Join(parent, "r1")
	runGit(t, repo, "branch", "refs/tags/odd")
	runGit(t, repo, "commit", "--allow-empty", "-m", "after the tag")
	out, err := exec.Command("git", "-C", repo, "describe", "--tags").Output() //nolint:noctx // test helper
	if err != nil {
		t.Fatal(err)
	}
	described := strings.TrimSpace(string(out))
	t.Chdir(repo)

	for _, name := range []string{"odd", described, "V1.0.0"} {
		for _, target := range []string{"", " " + parent} {
			for _, suffix := range []string{" --dry-run", ""} {
				line := "tag push " + name + target + suffix
				if out, err := runMachineCommand(t, line, "", "", false); err == nil {
					t.Errorf("%q succeeded; want an error:\n%s", line, out)
				}
			}
			line := "tag create " + name + target + " --dry-run"
			if out, err := runMachineCommand(t, line, "", "", false); err != nil || !strings.Contains(strings.ToLower(out), "would") {
				t.Errorf("%q: error = %v, want a tag that would be created:\n%s", line, err, out)
			}
		}
	}
	if got := remoteRefs(t, remote); got != "" {
		t.Errorf("names that are not tags pushed %q", got)
	}
}

// A repository whose tags cannot be read is not one without the tag.
func TestTagReportsUnreadableTags(t *testing.T) {
	for _, damaged := range []string{"packed-refs", "refs/tags/v1.0.0"} {
		t.Run(damaged, func(t *testing.T) {
			parent, _ := setupTaggedRepo(t, "v1.0.0")
			repo := filepath.Join(parent, "r1")
			if err := os.WriteFile(filepath.Join(repo, ".git", filepath.FromSlash(damaged)), []byte("garbage\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			t.Chdir(repo)
			for _, line := range []string{"tag push v1.0.0", "tag push v1.0.0 " + parent, "tag create v1.0.0 --dry-run"} {
				out, err := runMachineCommand(t, line, "", "", false)
				if err == nil || strings.Contains(out+err.Error(), "not found") {
					t.Errorf("%q: error = %v, want one that does not call the tag missing:\n%s", line, err, out)
				}
			}
		})
	}
}

// On macOS git stores this name in another Unicode form than the one given.
func TestTagFindsDecomposedName(t *testing.T) {
	const name = "cafe\u0301-1.0"
	parent, _ := setupTaggedRepo(t)
	t.Chdir(filepath.Join(parent, "r1"))
	if out, err := runMachineCommand(t, "tag create "+name, "", "", false); err != nil {
		t.Fatalf("create: %v\n%s", err, out)
	}
	if out, err := runMachineCommand(t, "tag create "+name+" --dry-run", "", "", false); err == nil {
		t.Errorf("the dry run did not find the tag:\n%s", out)
	}
	for _, target := range []string{"", " " + parent} {
		if out, err := runMachineCommand(t, "tag push "+name+target, "", "", false); err != nil {
			t.Errorf("push%s: %v\n%s", target, err, out)
		}
	}
}

// Force replaces a tag whose object is gone, which git cannot resolve.
func TestTagForceReplacesDamagedTag(t *testing.T) {
	parent, _ := setupTaggedRepo(t, "v1.0.0")
	repo := filepath.Join(parent, "r1")
	missing := strings.Repeat("1", 40) + "\n"
	if err := os.WriteFile(filepath.Join(repo, ".git", "refs", "tags", "v1.0.0"), []byte(missing), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(repo)
	if out, err := runMachineCommand(t, "tag create v1.0.0 "+parent, "", "", false); err != nil || !strings.Contains(out, "exists") {
		t.Errorf("the damaged tag was not reported as existing: %v\n%s", err, out)
	}
	if out, err := runMachineCommand(t, "tag create v1.0.0 --force "+parent, "", "", false); err != nil {
		t.Errorf("force did not replace the damaged tag: %v\n%s", err, out)
	}
	runGit(t, repo, "rev-parse", "--verify", "v1.0.0^{commit}")
}

func TestTagMachineFormatOnCurrentRepository(t *testing.T) {
	parent, _ := setupTaggedRepo(t)
	t.Chdir(filepath.Join(parent, "r1"))
	for _, step := range []struct{ line, status string }{
		{"tag push --all", "no-tags"},
		{"tag create v1.0.0 --dry-run", "would-create"},
		{"tag create v1.0.0", "tag-created"},
		{"tag push v1.0.0 --dry-run", "would-push"},
		{"tag push v1.0.0", "tag-pushed"},
		{"tag push --all", "tag-pushed"},
	} {
		out, err := runMachineCommand(t, step.line+" --quiet --format json", "", "", false)
		if err != nil {
			t.Errorf("%q: %v", step.line, err)
		}
		var document TagJSONOutput
		if jsonErr := json.Unmarshal([]byte(out), &document); jsonErr != nil {
			t.Errorf("%q: not one document: %v\n%s", step.line, jsonErr, out)
			continue
		}
		if len(document.Repositories) != 1 || document.Repositories[0].Status != step.status || document.Repositories[0].Path != "r1" {
			t.Errorf("%q: repositories = %+v, want r1 with %s", step.line, document.Repositories, step.status)
		}
	}
}

// Input that names no valid target must fail before a tag is made or sent.
func TestTagRejectsInvalidInput(t *testing.T) {
	parent, remote := setupTaggedRepo(t, "v1.0.0")
	repo := filepath.Join(parent, "r1")
	t.Chdir(repo)
	missing := filepath.Join(parent, "missing")
	for _, line := range []string{
		"tag create v2.0.0 " + missing,
		"tag create v2.0.0 " + parent + " extra",
		"tag create v2.0.0 " + parent + " --format nope",
		"tag create v2.0.0 --format nope",
		"tag push v1.0.0 --format nope",
		"tag push --all --format nope",
		"tag push --all " + parent + " --format nope",
		"tag auto " + missing,
		"tag auto " + parent,
		"tag auto " + repo + " extra",
	} {
		if out, err := runMachineCommand(t, line, "", "", false); err == nil {
			t.Errorf("%q succeeded; want an error:\n%s", line, out)
		}
	}
	if got := localTags(t, repo); got != "v1.0.0" {
		t.Errorf("rejected commands left tags %q", got)
	}
	if got := remoteRefs(t, remote); got != "" {
		t.Errorf("rejected commands pushed %q", got)
	}
}

func TestTagAutoUsesDirectory(t *testing.T) {
	parent, _ := setupTaggedRepo(t, "v1.2.3")
	here, _ := setupTaggedRepo(t, "v5.0.0")
	there := filepath.Join(parent, "r1")
	t.Chdir(filepath.Join(here, "r1"))

	if out, err := runMachineCommand(t, "tag auto --dry-run "+there, "", "", false); err != nil || !strings.Contains(out, "v1.2.4") {
		t.Errorf("dry run: error = %v, output = %q, want v1.2.4", err, out)
	}
	if out, err := runMachineCommand(t, "tag auto "+there, "", "", false); err != nil {
		t.Fatalf("tag auto: %v\n%s", err, out)
	}
	if got := localTags(t, there); got != "v1.2.3 v1.2.4" {
		t.Errorf("named repository has tags %q", got)
	}
	if got := localTags(t, "."); got != "v5.0.0" {
		t.Errorf("current repository has tags %q, want it untouched", got)
	}
}
