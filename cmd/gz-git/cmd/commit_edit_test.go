// Copyright (c) 2025 Gizzahub
// SPDX-License-Identifier: MIT

package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// useCommitEditor points $EDITOR at a shell script with the given body; "$1"
// is the message file.
func useCommitEditor(t *testing.T, body string) {
	t.Helper()
	editor := filepath.Join(t.TempDir(), "editor")
	if err := os.WriteFile(editor, []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("EDITOR", editor)
}

// Canceling the editor must leave every repository uncommitted, with or
// without --yes (ISSUE-103).
func TestCommitEditCanceledCommitsNothing(t *testing.T) {
	for _, yes := range []bool{false, true} {
		t.Run(map[bool]string{false: "preview", true: "yes"}[yes], func(t *testing.T) {
			setCommitTestGlobals(t)
			isolateConfigHome(t)
			commitYes, commitEdit = yes, true
			useCommitEditor(t, `: > "$1"`)

			parent := t.TempDir()
			repo := makeDirtyRepoUnder(t, parent, "r1")
			before := headSubject(t, repo)

			commitJSON = `{"r1":"feat: x"}`
			if err := runCommit(commitCmd, []string{parent}); err != nil {
				t.Fatalf("runCommit: %v", err)
			}
			if after := headSubject(t, repo); after != before {
				t.Errorf("a commit was created: HEAD %q, was %q", after, before)
			}
		})
	}
}

// A machine caller that cancels the editor still receives one document, the
// preview, and the notice stays out of it.
func TestCommitEditCanceledMachineFormatWritesPreview(t *testing.T) {
	setCommitTestGlobals(t)
	isolateConfigHome(t)
	commitYes, commitEdit = false, true
	commitFlags.Format = "json"
	useCommitEditor(t, `: > "$1"`)

	parent := t.TempDir()
	repo := makeDirtyRepoUnder(t, parent, "r1")
	before := headSubject(t, repo)

	var err error
	out := captureStdout(t, func() { err = runCommit(commitCmd, []string{parent}) })
	if err != nil {
		t.Fatalf("runCommit: %v", err)
	}
	var document CommitJSONOutput
	if jsonErr := json.Unmarshal([]byte(out), &document); jsonErr != nil {
		t.Fatalf("stdout is not one document: %v\n%s", jsonErr, out)
	}
	if document.TotalDirty != 1 || document.TotalCommitted != 0 {
		t.Errorf("dirty = %d, committed = %d; want 1 and 0", document.TotalDirty, document.TotalCommitted)
	}
	if after := headSubject(t, repo); after != before {
		t.Errorf("a commit was created: HEAD %q, was %q", after, before)
	}
}

// The edited message is the one committed, exactly once.
func TestCommitEditCommitsEditedMessage(t *testing.T) {
	setCommitTestGlobals(t)
	isolateConfigHome(t)
	commitYes, commitEdit = false, true
	useCommitEditor(t, `printf 'r1: feat: edited\n' > "$1"`)

	parent := t.TempDir()
	repo := makeDirtyRepoUnder(t, parent, "r1")
	before := headSubject(t, repo)

	commitJSON = `{"r1":"feat: x"}`
	if err := runCommit(commitCmd, []string{parent}); err != nil {
		t.Fatalf("runCommit: %v", err)
	}
	if got := headSubject(t, repo); got != "feat: edited" {
		t.Fatalf("HEAD subject = %q, want the edited message", got)
	}
	parentSubject := gitOutputForIntegrateRun(t, repo, "log", "-1", "--skip=1", "--format=%s")
	if parentSubject != before {
		t.Errorf("parent of HEAD = %q, want %q: more than one commit was made", parentSubject, before)
	}
}

// -e commits after the editor closes, which --dry-run forbids, so the
// combination is refused before the editor opens (ISSUE-105).
func TestCommitEditRejectsDryRun(t *testing.T) {
	setCommitTestGlobals(t)
	isolateConfigHome(t)
	commitYes, commitEdit = false, true
	commitFlags.DryRun = true
	opened := filepath.Join(t.TempDir(), "opened")
	useCommitEditor(t, `: > '`+opened+`'; printf 'r1: feat: edited\n' > "$1"`)

	parent := t.TempDir()
	repo := makeDirtyRepoUnder(t, parent, "r1")
	before := headSubject(t, repo)

	err := runCommit(commitCmd, []string{parent})
	if err == nil || !strings.Contains(err.Error(), "--dry-run") {
		t.Fatalf("runCommit error = %v, want a --dry-run refusal", err)
	}
	if _, statErr := os.Stat(opened); statErr == nil {
		t.Error("the editor was opened")
	}
	if after := headSubject(t, repo); after != before {
		t.Errorf("a commit was created: HEAD %q, was %q", after, before)
	}
}

// --all fills the editor, and the edited message is what gets committed
// (ISSUE-105).
func TestCommitEditAllMessageIsEditable(t *testing.T) {
	setCommitTestGlobals(t)
	isolateConfigHome(t)
	origAll := commitAll
	t.Cleanup(func() { commitAll = origAll })
	commitYes, commitEdit, commitAll = true, true, "chore: common"
	useCommitEditor(t, `grep -qx 'r1: chore: common' "$1" || exit 1
printf 'r1: feat: edited\n' > "$1"`)

	parent := t.TempDir()
	repo := makeDirtyRepoUnder(t, parent, "r1")

	if err := runCommit(commitCmd, []string{parent}); err != nil {
		t.Fatalf("runCommit: %v", err)
	}
	if got := headSubject(t, repo); got != "feat: edited" {
		t.Errorf("HEAD subject = %q, want the edited message", got)
	}
}
