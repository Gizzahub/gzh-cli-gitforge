// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package tasksync

import (
	"archive/tar"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCancelConflictPreservesEditsBeforeAbort(t *testing.T) {
	for _, tc := range []struct {
		name string
		want Outcome
	}{
		{name: "tracked edits", want: OutcomeCanceled},
		{name: "unmerged index", want: OutcomeCanceled},
		{name: "untracked residue", want: OutcomeUncertain},
		{name: "unsupported symlink", want: OutcomeUncertain},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, true)
			parent, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(parent, 0o700); err != nil {
				t.Fatal(err)
			}
			paused := PrepareWithConflicts(t.Context(), f.request(), parent, []string{"shared.txt"})
			if paused.Conflict == nil || paused.Outcome != OutcomeConflict {
				t.Fatalf("prepare = %+v, want checkpoint", paused)
			}
			checkpoint := *paused.Conflict
			scratch := checkpoint.ScratchPath
			t.Cleanup(func() {
				runGit(t, f.canonical, "worktree", "remove", "--force", "--", scratch)
			})
			stagedBytes, stagePath := "staged\x00\xff\n", ":shared.txt"
			if tc.name == "tracked edits" {
				stagedBytes = strings.Repeat(stagedBytes, 120_000)
			}
			if tc.name == "unmerged index" {
				stagedBytes, stagePath = "source\n", ":2:shared.txt"
			} else {
				write(t, filepath.Join(scratch, "shared.txt"), stagedBytes)
				runGit(t, scratch, "add", "--", "shared.txt")
			}
			stagedOID := gitOutput(t, scratch, "rev-parse", stagePath)
			worktreeBytes := "unstaged\x00\xfe\n"
			write(t, filepath.Join(scratch, "shared.txt"), worktreeBytes)
			switch tc.name {
			case "untracked residue":
				write(t, filepath.Join(scratch, "new.bin"), "\x00\xff\x00")
			case "unsupported symlink":
				if err := os.Symlink("shared.txt", filepath.Join(scratch, "new.link")); err != nil {
					t.Fatal(err)
				}
			}
			result := CancelConflict(t.Context(), checkpoint, parent)
			if result.Outcome != tc.want || result.Preservation == nil || !result.RetainedScratch {
				t.Fatalf("cancel = %+v, want %s with preservation evidence", result, tc.want)
			}
			if head := gitOutput(t, f.task, "rev-parse", "HEAD"); head != f.taskHead {
				t.Fatalf("original task HEAD changed to %s", head)
			}
			if tc.name == "unsupported symlink" {
				if result.Preservation.SHA256 != "" || !strings.Contains(result.Reason, "regular files") {
					t.Fatalf("unsupported input produced a confirmed archive: %+v", result)
				}
				if head := gitOutput(t, scratch, "rev-parse", "HEAD"); head != checkpoint.ScratchHEAD {
					t.Fatalf("failed archival changed scratch HEAD to %s", head)
				}
				return
			}
			if head := gitOutput(t, scratch, "rev-parse", "HEAD"); head != f.taskHead {
				t.Fatalf("cancel did not restore scratch HEAD: %s", head)
			}
			entries := readCancelArchive(t, parent, *result.Preservation)
			if entries["worktree/shared.txt"] != worktreeBytes || entries["objects/"+stagedOID] != stagedBytes || entries["git/index"] == "" {
				t.Fatal("preserved artifact is missing the worktree, staged blob or index")
			}
			var manifest cancelManifest
			if err := json.Unmarshal([]byte(entries["checkpoint.json"]), &manifest); err != nil {
				t.Fatal(err)
			}
			if entries["git/rebase-merge/onto"] != f.source+"\n" ||
				gitOutput(t, f.canonical, "rev-parse", manifest.OriginalRef) != f.taskHead ||
				gitOutput(t, f.canonical, "rev-parse", manifest.ScratchRef) != checkpoint.ScratchHEAD {
				t.Fatal("preserved artifact does not bind rebase state and reachable commits")
			}
			if tc.name == "untracked residue" && entries["worktree/new.bin"] != "\x00\xff\x00" {
				t.Fatal("untracked bytes were not preserved")
			}
		})
	}
}

func readCancelArchive(t *testing.T, parent string, artifact ConflictArtifact) map[string]string {
	t.Helper()
	root, err := os.OpenRoot(parent)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	file, err := root.Open(filepath.Join(artifact.ID, cancelArchiveName))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()

	digest := sha256.New()
	reader := io.TeeReader(file, digest)
	archive := tar.NewReader(reader)
	entries := make(map[string]string)
	for {
		header, err := archive.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(io.LimitReader(archive, 2<<20))
		if err != nil {
			t.Fatal(err)
		}
		entries[header.Name] = string(data)
	}
	if _, err := io.Copy(io.Discard, reader); err != nil {
		t.Fatal(err)
	}
	if got := hex.EncodeToString(digest.Sum(nil)); got != artifact.SHA256 {
		t.Fatalf("artifact digest = %s, want %s", got, artifact.SHA256)
	}
	return entries
}
