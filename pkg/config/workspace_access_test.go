// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package config

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkspacePushAccessFindsParentDeclaration(t *testing.T) {
	root := t.TempDir()
	repoPath := filepath.Join(root, "tasuku-repo")
	if err := os.MkdirAll(repoPath, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".gz-git.yaml"), []byte(`version: "1.0"
workspaces:
  tasuku-repo:
    access: read-only
`), 0o644); err != nil {
		t.Fatal(err)
	}
	// A child config must not hide the parent workspace's access contract.
	if err := os.WriteFile(filepath.Join(repoPath, ".gz-git.yaml"), []byte("version: \"1.0\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	access, source, err := WorkspacePushAccess(repoPath)
	if err != nil {
		t.Fatalf("WorkspacePushAccess() error = %v", err)
	}
	if access != WorkspaceAccessReadOnly {
		t.Fatalf("WorkspacePushAccess() access = %q, want %q", access, WorkspaceAccessReadOnly)
	}
	canonicalRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	if source != filepath.Join(canonicalRoot, ".gz-git.yaml") {
		t.Fatalf("WorkspacePushAccess() source = %q", source)
	}
}

func TestWorkspacePushAccessRejectsInvalidMode(t *testing.T) {
	root := t.TempDir()
	repoPath := filepath.Join(root, "foreign")
	if err := os.MkdirAll(repoPath, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".gz-git.yaml"), []byte(`version: "1.0"
workspaces:
  foreign:
    path: foreign
    access: maybe
`), 0o644); err != nil {
		t.Fatal(err)
	}

	_, _, err := WorkspacePushAccess(repoPath)
	if err == nil || !strings.Contains(err.Error(), "invalid access") {
		t.Fatalf("WorkspacePushAccess() error = %v, want invalid access", err)
	}
}

func TestWorkspacePushAccessProtectsDescendantRepository(t *testing.T) {
	root := t.TempDir()
	repoPath := filepath.Join(root, "vendor", "child")
	if err := os.MkdirAll(repoPath, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".gz-git.yaml"), []byte(`version: "1.0"
workspaces:
  vendor:
    access: read-only
`), 0o644); err != nil {
		t.Fatal(err)
	}

	access, _, err := WorkspacePushAccess(repoPath)
	if err != nil {
		t.Fatal(err)
	}
	if !access.IsReadOnly() {
		t.Fatalf("access = %q, want read-only", access)
	}
}

func TestWorkspacePushAccessDiscoversOwnerThroughSymlink(t *testing.T) {
	root := t.TempDir()
	external := t.TempDir()
	linked := filepath.Join(root, "linked")
	if err := os.Symlink(external, linked); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".gz-git.yaml"), []byte(`version: "1.0"
workspaces:
  linked:
    access: read-only
`), 0o644); err != nil {
		t.Fatal(err)
	}

	access, _, err := WorkspacePushAccess(linked)
	if err != nil {
		t.Fatal(err)
	}
	if !access.IsReadOnly() {
		t.Fatalf("access = %q, want read-only", access)
	}
}

func TestWorkspacePushAccessFollowsExternalChildParent(t *testing.T) {
	owner := t.TempDir()
	external := t.TempDir()
	workspacePath := filepath.Join(external, "vendor")
	repoPath := filepath.Join(workspacePath, "child")
	if err := os.MkdirAll(repoPath, 0o755); err != nil {
		t.Fatal(err)
	}
	ownerConfig := filepath.Join(owner, ".gz-git.yaml")
	if err := os.WriteFile(ownerConfig, []byte("version: \"1.0\"\nworkspaces:\n  vendor:\n    path: "+workspacePath+"\n    access: read-only\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspacePath, ".gz-git.yaml"), []byte("version: \"1.0\"\nparent: "+ownerConfig+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	access, _, err := WorkspacePushAccess(repoPath)
	if err != nil {
		t.Fatal(err)
	}
	if !access.IsReadOnly() {
		t.Fatalf("access = %q, want read-only through parent config", access)
	}
}

func TestWorkspacePushAccessUsesConfigLinkTargetBase(t *testing.T) {
	owner := t.TempDir()
	external := t.TempDir()
	workspacePath := filepath.Join(external, "vendor")
	if err := os.MkdirAll(workspacePath, 0o755); err != nil {
		t.Fatal(err)
	}
	ownerConfig := filepath.Join(owner, ".gz-git.yaml")
	if err := os.WriteFile(ownerConfig, []byte("version: \"1.0\"\nworkspaces:\n  vendor:\n    path: "+workspacePath+"\n    access: read-only\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(ownerConfig, filepath.Join(workspacePath, ".gz-git.yaml")); err != nil {
		t.Fatal(err)
	}

	access, _, err := WorkspacePushAccess(workspacePath)
	if err != nil {
		t.Fatal(err)
	}
	if !access.IsReadOnly() {
		t.Fatalf("access = %q, want read-only through configLink", access)
	}
}

func TestWorkspacePushAccessReadOnlyWinsOverOverlappingReadWrite(t *testing.T) {
	root := t.TempDir()
	repoPath := filepath.Join(root, "vendor", "child")
	if err := os.MkdirAll(repoPath, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".gz-git.yaml"), []byte(`version: "1.0"
workspaces:
  ancestor:
    path: vendor
    access: read-only
  child:
    path: vendor/child
    access: read-write
`), 0o644); err != nil {
		t.Fatal(err)
	}

	for range 20 {
		access, _, err := WorkspacePushAccess(repoPath)
		if err != nil {
			t.Fatal(err)
		}
		if !access.IsReadOnly() {
			t.Fatalf("access = %q, want read-only to win", access)
		}
	}
}

func TestWorkspacePushAccessUsesRepositoryMarker(t *testing.T) {
	repoPath := t.TempDir()
	cmd := exec.CommandContext(context.Background(), "git", "-C", repoPath, "init")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %s: %v", output, err)
	}
	if err := RecordWorkspaceReadOnly(context.Background(), repoPath); err != nil {
		t.Fatal(err)
	}

	access, source, err := WorkspacePushAccess(repoPath)
	if err != nil {
		t.Fatal(err)
	}
	if !access.IsReadOnly() || !strings.HasSuffix(source, filepath.Join(".git", "config")) {
		t.Fatalf("access/source = %q/%q, want read-only local marker", access, source)
	}
}

func TestReadWriteMarkerCannotOverrideAncestorReadOnly(t *testing.T) {
	root := t.TempDir()
	repoPath := filepath.Join(root, "foreign")
	if err := os.MkdirAll(repoPath, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(context.Background(), "git", "-C", repoPath, "init")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %s: %v", output, err)
	}
	if err := os.WriteFile(filepath.Join(root, ".gz-git.yaml"), []byte(`version: "1.0"
workspaces:
  foreign:
    access: read-only
`), 0o644); err != nil {
		t.Fatal(err)
	}
	marker := exec.CommandContext(context.Background(), "git", "-C", repoPath, "config", "--local", "gz-git.workspaceAccess", "read-write")
	if output, err := marker.CombinedOutput(); err != nil {
		t.Fatalf("set marker: %s: %v", output, err)
	}

	access, _, err := WorkspacePushAccess(repoPath)
	if err != nil {
		t.Fatal(err)
	}
	if !access.IsReadOnly() {
		t.Fatalf("access = %q, want ancestor read-only to win", access)
	}
}

func writeAccessConfig(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

const vendorReadOnly = "workspaces:\n  vendor:\n    path: vendor\n    access: read-only\n"

func TestWorkspacePushAccessFollowsParentDirectory(t *testing.T) {
	root := t.TempDir()
	repoPath := filepath.Join(root, "vendor", "lib")
	writeAccessConfig(t, filepath.Join(root, "owner", ".gz-git.yaml"), "workspaces:\n  vendor:\n    path: ../vendor\n    access: read-only\n")
	writeAccessConfig(t, filepath.Join(root, "vendor", ".gz-git.yaml"), "parent: ../owner/\n")

	access, _, err := WorkspacePushAccess(repoPath)
	if err != nil || !access.IsReadOnly() {
		t.Fatalf("access = %q, %v, want read-only through a parent directory", access, err)
	}
}

// `workspace sync` resolves a linked config's paths next to the link.
func TestWorkspacePushAccessUsesConfigLinkBase(t *testing.T) {
	shared, root := t.TempDir(), t.TempDir()
	writeAccessConfig(t, filepath.Join(shared, "shared.yaml"), vendorReadOnly)
	if err := os.Symlink(filepath.Join(shared, "shared.yaml"), filepath.Join(root, ".gz-git.yaml")); err != nil {
		t.Fatal(err)
	}

	access, _, err := WorkspacePushAccess(filepath.Join(root, "vendor", "lib"))
	if err != nil || !access.IsReadOnly() {
		t.Fatalf("access = %q, %v, want read-only next to the link", access, err)
	}
}

func TestWorkspaceDeclaredReadOnly(t *testing.T) {
	root := t.TempDir()
	other := t.TempDir()
	lib := filepath.Join(root, "vendor", "lib")
	app := filepath.Join(root, "app")
	outside := filepath.Join(other, "vendor", "lib")
	writeAccessConfig(t, filepath.Join(root, ".gz-git.yaml"), vendorReadOnly)
	writeAccessConfig(t, filepath.Join(other, "custom.yaml"), vendorReadOnly)
	broken := filepath.Join(other, "broken.yaml")
	writeAccessConfig(t, broken, "workspaces: [")

	for _, tc := range []struct {
		name, repo string
		configs    []string
		want       bool
		wantErr    bool
	}{
		{name: "config above", repo: lib, want: true},
		{name: "sibling", repo: app},
		{name: "outside without its config", repo: outside},
		{name: "outside with its config", repo: outside, configs: []string{filepath.Join(other, "custom.yaml")}, want: true},
		{name: "broken config", repo: app, configs: []string{broken}, wantErr: true},
		{name: "answer despite a broken config", repo: outside, configs: []string{broken, filepath.Join(other, "custom.yaml")}, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := WorkspaceDeclaredReadOnly(tc.repo, tc.configs...)
			if got != tc.want || (err != nil) != tc.wantErr {
				t.Fatalf("WorkspaceDeclaredReadOnly = %v, %v, want %v, error %v", got, err, tc.want, tc.wantErr)
			}
		})
	}
}

// A record left by an earlier sync must not outlive the declaration.
func TestWorkspaceDeclaredReadOnlyIgnoresMarker(t *testing.T) {
	repoPath := t.TempDir()
	if output, err := exec.CommandContext(context.Background(), "git", "-C", repoPath, "init").CombinedOutput(); err != nil {
		t.Fatalf("git init: %s: %v", output, err)
	}
	if err := RecordWorkspaceReadOnly(context.Background(), repoPath); err != nil {
		t.Fatal(err)
	}
	if readOnly, err := WorkspaceDeclaredReadOnly(repoPath); err != nil || readOnly {
		t.Fatalf("WorkspaceDeclaredReadOnly = %v, %v, want false", readOnly, err)
	}
}
