// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package tasksync

import (
	"archive/tar"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRestoreConflictArtifactPreservesIndependentEdits(t *testing.T) {
	f := newFixture(t, true)
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(parent, 0o700); err != nil {
		t.Fatal(err)
	}
	paused := PrepareWithConflicts(t.Context(), f.request(), parent, []string{"shared.txt"})
	if paused.Outcome != OutcomeConflict || paused.Conflict == nil {
		t.Fatalf("prepare = %+v, want checkpoint", paused)
	}
	checkpoint := *paused.Conflict
	scratch := checkpoint.ScratchPath
	t.Cleanup(func() {
		runGit(t, f.canonical, "worktree", "remove", "--force", "--", scratch)
	})
	const staged = "staged\x00\xff\n"
	const unstaged = "unstaged\x00\xfe\n"
	write(t, filepath.Join(scratch, "shared.txt"), staged)
	runGit(t, scratch, "add", "--", "shared.txt")
	stagedOID := gitOutput(t, scratch, "rev-parse", ":shared.txt")
	write(t, filepath.Join(scratch, "shared.txt"), unstaged)
	if err := os.Chmod(filepath.Join(scratch, "shared.txt"), 0o700); err != nil {
		t.Fatal(err)
	}
	result := CancelConflict(t.Context(), checkpoint, parent)
	if result.Outcome != OutcomeCanceled || result.Preservation == nil {
		t.Fatalf("cancel = %+v, want preserved abort", result)
	}

	runGit(t, f.canonical, "worktree", "remove", "--", f.task)
	count := worktreeCount(t, f.canonical)
	before, err := os.ReadDir(parent)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := PreviewConflictRestore(t.Context(), checkpoint, parent, *result.Preservation)
	if err != nil || plan.Artifact != *result.Preservation || plan.Files == 0 || plan.Bytes == 0 {
		t.Fatalf("preview = %+v, %v", plan, err)
	}
	wrong := plan
	wrong.Artifact.SHA256 = strings.Repeat("0", 64)
	if failed, err := RestoreConflictArtifact(t.Context(), checkpoint, parent, wrong); err == nil || failed.ID != "" {
		t.Fatalf("restore with wrong archive digest = %+v, %v", failed, err)
	}
	afterPreview, err := os.ReadDir(parent)
	if err != nil || len(afterPreview) != len(before) || worktreeCount(t, f.canonical) != count {
		t.Fatalf("preview or rejected restore changed storage or worktrees: %v", err)
	}

	restored, err := RestoreConflictArtifact(t.Context(), checkpoint, parent, plan)
	if err != nil || !restored.Complete || restored.ID == "" {
		t.Fatalf("restore = %+v, %v", restored, err)
	}
	dir := filepath.Join(parent, restored.ID)
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	for name, want := range map[string]string{
		"worktree/shared.txt": unstaged, "objects/" + stagedOID: staged,
		"git/rebase-merge/onto": f.source + "\n",
	} {
		data, err := root.ReadFile(name)
		if err != nil || string(data) != want {
			t.Fatalf("restored %s did not match the checkpoint: %v", name, err)
		}
	}
	worktreeFile, err := root.Stat("worktree/shared.txt")
	if err != nil || worktreeFile.Mode().Perm() != 0o700 {
		t.Fatalf("working-file executable mode was not preserved: %v", err)
	}
	stagedPath := filepath.Join(dir, "objects", stagedOID)
	if gitOutput(t, f.canonical, "hash-object", "--no-filters", "--", stagedPath) != stagedOID {
		t.Fatal("restored staged bytes do not hash to the original Git blob")
	}
	index, err := root.ReadFile("git/index")
	expected := readCancelArchive(t, parent, plan.Artifact)["git/index"]
	if err != nil || len(index) == 0 || string(index) != expected {
		t.Fatalf("restored raw index did not match the sealed archive: %v", err)
	}
	if worktreeCount(t, f.canonical) != count || gitOutput(t, f.canonical, "rev-parse", "refs/heads/task/demo") != f.taskHead {
		t.Fatal("restoring files changed the Git worktree inventory or original branch")
	}
}

func TestRestoreRejectsNonRegularAndAdministrativeArchivePaths(t *testing.T) {
	for _, entry := range []tar.Header{
		{Name: "../outside", Typeflag: tar.TypeReg},
		{Name: "worktree/../outside", Typeflag: tar.TypeReg},
		{Name: "worktree/.GIT/config", Typeflag: tar.TypeReg},
		{Name: "worktree/link", Typeflag: tar.TypeSymlink, Linkname: "/outside"},
		{Name: "worktree/hardlink", Typeflag: tar.TypeLink, Linkname: "worktree/file"},
		{Name: "git/HEAD", Typeflag: tar.TypeReg},
		{Name: "objects/abcdef", Typeflag: tar.TypeReg},
		{Name: "worktree/setuid", Typeflag: tar.TypeReg, Mode: 0o4755},
	} {
		if validRestoreEntry(&entry, 40) {
			t.Errorf("accepted unsafe restore path %s (type %d)", entry.Name, entry.Typeflag)
		}
	}
}
