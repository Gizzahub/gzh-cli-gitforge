// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package tasksync

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/gizzahub/gzh-cli-gitforge/internal/gitcmd"
)

// ContinueConflict replays a staged conflict resolution in the retained
// scratch worktree and serializes other recovery operations on that checkout.
// The scratch is kept for the caller to record or inspect the result.
func ContinueConflict(ctx context.Context, checkpoint ConflictCheckpoint, scratchParent string) Result {
	request := checkpoint.Request
	if err := validateRequest(request); err != nil {
		return refused(err)
	}
	storage, err := openConflictStorage(request, scratchParent)
	if err != nil {
		return refused(err)
	}
	defer storage.Close()
	scratch, err := reopenConflictScratch(storage, checkpoint)
	if err != nil {
		return refused(err)
	}
	lock, err := scratch.lockOperation()
	if err != nil {
		return refused(err)
	}
	defer lock.Close()
	executor, err := newExecutor()
	if err != nil {
		return refused(err)
	}
	allowed, err := conflictPathSet(checkpoint.AllowedPaths)
	if err != nil {
		return refused(err)
	}
	if err := verifyConflictResolution(ctx, executor, checkpoint, scratch, allowed); err != nil {
		return refused(err)
	}

	return continueScratch(ctx, executor, checkpoint, scratch, allowed)
}

func reopenConflictScratch(storage *os.Root, checkpoint ConflictCheckpoint) (scratchWorktree, error) {
	root := filepath.Dir(checkpoint.ScratchPath)
	if filepath.Dir(root) != storage.Name() || filepath.Base(checkpoint.ScratchPath) != "worktree" {
		return scratchWorktree{}, fmt.Errorf("checkpoint is outside the approved scratch storage")
	}
	rootInfo, err := storage.Lstat(filepath.Base(root))
	if err != nil || !rootInfo.IsDir() || rootInfo.Mode().Perm() != 0o700 {
		return scratchWorktree{}, fmt.Errorf("checkpoint scratch directory is unavailable")
	}
	return scratchWorktree{
		root: root, path: checkpoint.ScratchPath, adminID: checkpoint.ScratchGitDir,
		storage: storage, rootInfo: rootInfo,
	}, nil
}

func continueScratch(ctx context.Context, executor *gitcmd.Executor, checkpoint ConflictCheckpoint, scratch scratchWorktree, allowed map[string]bool) Result {
	// The matching rebase state was created by replayScratch under the same
	// Git configuration restrictions, including disabled update-refs.
	result, err := runResult(ctx, executor, scratch.path,
		"-c", "rerere.enabled=false", "-c", "rebase.updateRefs=false",
		"-c", "commit.gpgsign=false", "-c", "core.attributesFile=/dev/null",
		"rebase", "--continue")
	if err != nil || scratch.verifyStorage() != nil {
		return retainedContinue(scratch, "scratch continuation outcome is uncertain")
	}
	if result.ExitCode != 0 {
		paused, err := ownedRebaseConflict(ctx, executor, scratch.path)
		if err != nil || !paused {
			return retainedContinue(scratch, "scratch continuation did not complete or reach a verified conflict")
		}
		next, err := observeConflictCheckpoint(ctx, executor, checkpoint.Request, scratch, allowed)
		if err != nil || next.RebaseHEAD == checkpoint.RebaseHEAD {
			return retainedContinue(scratch, "next conflict checkpoint cannot be verified")
		}
		result := retainedContinue(scratch, "pinned replay paused on the next allowed conflict")
		result.Outcome, result.OriginalUnchanged, result.Conflict = OutcomeConflict, true, next
		return result
	}
	return pinContinuedCandidate(ctx, executor, checkpoint.Request, scratch)
}

func retainedContinue(scratch scratchWorktree, reason string) Result {
	return Result{Outcome: OutcomeUncertain, Reason: reason, RetainedScratch: true, RetainedScratchPath: scratch.path}
}

func verifyConflictResolution(ctx context.Context, executor *gitcmd.Executor, checkpoint ConflictCheckpoint, scratch scratchWorktree, allowed map[string]bool) error {
	if err := verifyRetainedRebase(ctx, executor, checkpoint, scratch); err != nil {
		return err
	}
	scope, err := conflictPathSet(checkpoint.ConflictPaths)
	if err != nil {
		return err
	}
	for path := range scope {
		if !allowed[path] {
			return fmt.Errorf("checkpoint conflict path exceeds the approved scope")
		}
	}
	unmerged, err := output(ctx, executor, scratch.path, "ls-files", "--unmerged", "-z")
	if err != nil || unmerged != "" {
		return fmt.Errorf("scratch has unresolved index entries")
	}
	indexDigest, err := conflictIndexDigest(ctx, executor, scratch.path, scope)
	if err != nil || indexDigest != checkpoint.IndexDigest {
		return fmt.Errorf("scratch index changed outside the conflict paths")
	}
	if err := verifyStagedScratch(ctx, executor, scratch.path); err != nil {
		return err
	}
	return scratch.verifyStorage()
}

func verifyRetainedRebase(ctx context.Context, executor *gitcmd.Executor, checkpoint ConflictCheckpoint, scratch scratchWorktree) error {
	request := checkpoint.Request
	if err := scratch.verifyStorage(); err != nil {
		return err
	}
	if err := verifyConflictScratch(ctx, executor, request, scratch); err != nil {
		return err
	}
	if err := safeContinuationSurfaces(scratch); err != nil {
		return err
	}
	if !originalUnchanged(ctx, executor, request) {
		return fmt.Errorf("task or source changed since the conflict checkpoint")
	}
	head, err := oid(ctx, executor, scratch.path, "HEAD")
	if err != nil || head != checkpoint.ScratchHEAD {
		return fmt.Errorf("scratch HEAD differs from the checkpoint")
	}
	stopped, err := oid(ctx, executor, scratch.path, "REBASE_HEAD")
	if err != nil || stopped != checkpoint.RebaseHEAD {
		return fmt.Errorf("stopped replay commit differs from the checkpoint")
	}
	rebaseDigest, err := conflictRebaseDigest(scratch.adminID)
	if err != nil || rebaseDigest != checkpoint.RebaseDigest {
		return fmt.Errorf("scratch rebase metadata differs from the checkpoint")
	}
	return scratch.verifyStorage()
}

func safeContinuationSurfaces(scratch scratchWorktree) error {
	if err := safeExistingPath(scratch.path, ".git", false); err != nil {
		return err
	}
	for _, name := range []string{"HEAD", "index", "REBASE_HEAD", "ORIG_HEAD", "CHERRY_PICK_HEAD", "commondir", "gitdir", "logs/HEAD"} {
		if err := safeExistingPath(scratch.adminID, name, false); err != nil {
			return err
		}
	}
	for _, name := range []string{"HEAD.lock", "index.lock", "locked", "config.worktree", "rebase-apply", "sequencer", "MERGE_HEAD", "REVERT_HEAD", "BISECT_START"} {
		if _, err := os.Lstat(filepath.Join(scratch.adminID, name)); !os.IsNotExist(err) {
			return fmt.Errorf("foreign scratch metadata or a Git lock is present")
		}
	}
	return nil
}

func conflictIndexDigest(ctx context.Context, executor *gitcmd.Executor, path string, scope map[string]bool) (string, error) {
	index, err := output(ctx, executor, path, "ls-files", "--stage", "-z")
	if err != nil {
		return "", err
	}
	sum := sha256.New()
	for entry := range strings.SplitSeq(strings.TrimSuffix(index, "\x00"), "\x00") {
		if entry == "" {
			continue
		}
		_, name, ok := strings.Cut(entry, "\t")
		if !ok {
			return "", fmt.Errorf("scratch index entry cannot be classified")
		}
		if !scope[name] {
			_, _ = io.WriteString(sum, entry+"\x00")
		}
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

func verifyStagedScratch(ctx context.Context, executor *gitcmd.Executor, path string) error {
	flags, err := output(ctx, executor, path, "ls-files", "-v", "-z")
	if err != nil {
		return err
	}
	for entry := range strings.SplitSeq(strings.TrimSuffix(flags, "\x00"), "\x00") {
		if entry != "" && !strings.HasPrefix(entry, "H ") {
			return fmt.Errorf("scratch index has unsupported visibility flags")
		}
	}
	untracked, err := output(ctx, executor, path, "ls-files", "--others", "-z")
	if err != nil || untracked != "" {
		return fmt.Errorf("scratch has untracked or ignored files")
	}
	result, err := runResult(ctx, executor, path, "diff", "--quiet", "--no-ext-diff", "--no-textconv", "--ignore-submodules=none")
	if err != nil || result.ExitCode != 0 {
		return fmt.Errorf("scratch has unstaged changes or cannot be verified")
	}
	return nil
}

func conflictRebaseDigest(admin string) (string, error) {
	if err := safeExistingPath(admin, "rebase-merge", true); err != nil {
		return "", err
	}
	root, err := os.OpenRoot(filepath.Join(admin, "rebase-merge"))
	if err != nil {
		return "", err
	}
	defer root.Close()
	files, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return "", err
	}
	sum := sha256.New()
	remaining := int64(outputLimit)
	for _, file := range files {
		info, err := root.Lstat(file.Name())
		if err != nil || !info.Mode().IsRegular() || info.Size() > remaining {
			return "", fmt.Errorf("scratch rebase metadata exceeds its allowed surface or size")
		}
		f, err := root.Open(file.Name())
		if err != nil {
			return "", err
		}
		_, _ = fmt.Fprintf(sum, "%s\x00%d\x00", file.Name(), info.Size())
		read, readErr := io.Copy(sum, io.LimitReader(f, info.Size()+1))
		closeErr := f.Close()
		if readErr != nil || closeErr != nil || read != info.Size() {
			return "", fmt.Errorf("scratch rebase metadata changed during inspection")
		}
		remaining -= read
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

func pinContinuedCandidate(ctx context.Context, executor *gitcmd.Executor, request Request, scratch scratchWorktree) Result {
	if err := verifyConflictScratch(ctx, executor, request, scratch); err != nil {
		return retainedContinue(scratch, err.Error())
	}
	// Git identifies an active rebase by its backend directory. The merge
	// sequencer can finish while retaining the REBASE_HEAD pseudoref.
	for _, name := range []string{"rebase-merge", "rebase-apply"} {
		if _, err := os.Lstat(filepath.Join(scratch.adminID, name)); !os.IsNotExist(err) {
			return retainedContinue(scratch, "scratch rebase state is present or unreadable: "+name)
		}
	}
	if err := verifyStagedScratch(ctx, executor, scratch.path); err != nil {
		return retainedContinue(scratch, err.Error())
	}
	if _, err := run(ctx, executor, scratch.path, "diff", "--cached", "--quiet", "--no-ext-diff", "--no-textconv"); err != nil {
		return retainedContinue(scratch, "completed scratch still has staged changes")
	}
	candidate, err := oid(ctx, executor, scratch.path, "HEAD")
	if err != nil {
		return retainedContinue(scratch, "completed scratch HEAD cannot be verified")
	}
	if _, err := run(ctx, executor, scratch.path, "merge-base", "--is-ancestor", request.SourceOID, candidate); err != nil {
		return retainedContinue(scratch, "completed scratch HEAD is outside the pinned source history")
	}
	if !originalUnchanged(ctx, executor, request) || scratch.verifyStorage() != nil {
		return retainedContinue(scratch, "task, source, or scratch changed during continuation")
	}
	handle, err := randomHandle()
	if err != nil {
		return retainedContinue(scratch, "candidate handle creation failed")
	}
	if err := safeCommonSurfaces(request.CommonDir, handle); err != nil {
		return retainedContinue(scratch, err.Error())
	}
	result := retainedContinue(scratch, "candidate ref creation outcome is uncertain")
	descriptor := CandidateDescriptor{Handle: handle, CandidateOID: candidate, SourceOID: request.SourceOID, OriginalHEAD: request.ExpectedTaskHEAD, CommonDir: request.CommonDir}
	update, err := runResult(ctx, executor, request.CanonicalWorktree, "update-ref", "--no-deref",
		refPrefix+handle, candidate, strings.Repeat("0", len(candidate)))
	if err != nil {
		result.PossibleCandidate = &descriptor
		return result
	}
	if update.ExitCode != 0 {
		result.Reason = "candidate ref creation was rejected"
		return result
	}
	prepared := PreparedCandidate(descriptor)
	result.Prepared = &prepared
	if !originalUnchanged(ctx, executor, request) || scratch.verifyStorage() != nil {
		result.Reason = "task, source, or scratch changed after candidate ref creation"
		return result
	}
	result.Outcome, result.OriginalUnchanged = OutcomePrepared, true
	result.Reason = "rebased candidate prepared and scratch retained for recording"
	return result
}
