// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package tasksync

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/gizzahub/gzh-cli-gitforge/internal/gitcmd"
)

func validateConflictStorage(request Request, parent string) error {
	if err := safeWorktreePath(parent); err != nil {
		return err
	}
	info, err := os.Lstat(parent)
	if err != nil || info.Mode().Perm() != 0o700 {
		return fmt.Errorf("conflict storage must be a private directory with mode 0700")
	}
	protected := make([]os.FileInfo, 0, 3)
	for _, path := range []string{request.CanonicalWorktree, request.TaskWorktree, request.CommonDir} {
		entry, err := os.Stat(path)
		if err != nil {
			return fmt.Errorf("repository storage boundary cannot be verified")
		}
		protected = append(protected, entry)
	}
	for current := parent; ; current = filepath.Dir(current) {
		entry, err := os.Lstat(current)
		if err != nil || !entry.IsDir() {
			return fmt.Errorf("conflict storage path cannot be verified")
		}
		for _, boundary := range protected {
			if os.SameFile(entry, boundary) {
				return fmt.Errorf("conflict storage must be outside the repository worktrees and metadata")
			}
		}
		if filepath.Dir(current) == current {
			return nil
		}
	}
}

func observeConflictCheckpoint(ctx context.Context, exec *gitcmd.Executor, request Request, scratch scratchWorktree, allowed map[string]bool) (*ConflictCheckpoint, error) {
	if err := verifyConflictScratch(ctx, exec, request, scratch); err != nil {
		return nil, err
	}
	original, err := readRebaseCommit(scratch.adminID, "orig-head")
	if err != nil || original != request.ExpectedTaskHEAD {
		return nil, fmt.Errorf("scratch rebase original HEAD does not match the task")
	}
	onto, err := readRebaseCommit(scratch.adminID, "onto")
	if err != nil || onto != request.SourceOID {
		return nil, fmt.Errorf("scratch rebase target does not match the source")
	}
	head, err := oid(ctx, exec, scratch.path, "HEAD")
	if err != nil {
		return nil, fmt.Errorf("verify conflicted scratch HEAD: %w", err)
	}
	stopped, err := oid(ctx, exec, scratch.path, "REBASE_HEAD")
	if err != nil {
		return nil, fmt.Errorf("verify stopped replay commit: %w", err)
	}
	if _, err := run(ctx, exec, scratch.path, "merge-base", "--is-ancestor", request.SourceOID, head); err != nil {
		return nil, fmt.Errorf("scratch HEAD is outside the pinned source history")
	}
	if _, err := run(ctx, exec, scratch.path, "merge-base", "--is-ancestor", stopped, request.ExpectedTaskHEAD); err != nil {
		return nil, fmt.Errorf("stopped replay commit is outside the pinned task history")
	}
	paths, err := output(ctx, exec, scratch.path, "diff", "--no-renames", "--no-ext-diff", "--no-textconv", "--name-only", "--diff-filter=U", "-z")
	if err != nil || paths == "" || !strings.HasSuffix(paths, "\x00") {
		return nil, fmt.Errorf("conflicted index paths cannot be verified")
	}
	conflicts := strings.Split(strings.TrimSuffix(paths, "\x00"), "\x00")
	for _, path := range conflicts {
		if !allowed[path] {
			return nil, fmt.Errorf("scratch has an unapproved conflict path")
		}
	}
	if !originalUnchanged(ctx, exec, request) {
		return nil, fmt.Errorf("task or source changed while retaining conflicts")
	}
	allowedPaths := make([]string, 0, len(allowed))
	for path := range allowed {
		allowedPaths = append(allowedPaths, path)
	}
	sort.Strings(allowedPaths)
	return &ConflictCheckpoint{
		Request: request, ScratchPath: scratch.path, ScratchGitDir: scratch.adminID,
		ScratchHEAD: head, RebaseHEAD: stopped, ConflictPaths: conflicts, AllowedPaths: allowedPaths,
	}, nil
}

func verifyConflictScratch(ctx context.Context, exec *gitcmd.Executor, request Request, scratch scratchWorktree) error {
	if filepath.Dir(scratch.path) != scratch.root || filepath.Dir(scratch.adminID) != filepath.Join(request.CommonDir, "worktrees") {
		return fmt.Errorf("scratch paths do not match the owned root and repository")
	}
	if err := safeWorktreePath(scratch.path); err != nil {
		return err
	}
	if err := safeWorktreePath(scratch.adminID); err != nil {
		return err
	}
	for _, ref := range []struct {
		flag string
		want string
	}{
		{"--show-toplevel", scratch.path},
		{"--git-dir", scratch.adminID},
		{"--git-common-dir", request.CommonDir},
	} {
		got, err := output(ctx, exec, scratch.path, "rev-parse", "--path-format=absolute", ref.flag)
		if err != nil || got != ref.want {
			return fmt.Errorf("scratch worktree identity changed")
		}
	}
	linked, err := scratchListed(ctx, exec, request.CanonicalWorktree, scratch.path)
	if err != nil || !linked {
		return fmt.Errorf("scratch worktree is not registered in the repository")
	}
	branch, err := runResult(ctx, exec, scratch.path, "symbolic-ref", "--quiet", "HEAD")
	if err != nil || branch == nil || branch.ExitCode != 1 {
		return fmt.Errorf("scratch worktree is not detached")
	}
	return nil
}

func readRebaseCommit(gitDir, name string) (string, error) {
	path := filepath.Join("rebase-merge", name)
	if err := safeExistingPath(gitDir, path, false); err != nil {
		return "", err
	}
	root, err := os.OpenRoot(gitDir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	f, err := root.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 66))
	value := strings.TrimSuffix(string(data), "\n")
	if err != nil || !validOID(value) {
		return "", fmt.Errorf("invalid rebase commit metadata")
	}
	return value, nil
}
