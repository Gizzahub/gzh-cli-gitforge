// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package tasksync

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/gizzahub/gzh-cli-gitforge/internal/gitcmd"
)

const cancelArtifactPrefix = "gzh-task-sync-cancel-"

// CancelConflict preserves the scratch edits and rebase state before aborting.
// It serializes recovery on the scratch checkout and requires approved storage.
func CancelConflict(ctx context.Context, checkpoint ConflictCheckpoint, scratchParent string) Result {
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
	if err := verifyRetainedRebase(ctx, executor, checkpoint, scratch); err != nil {
		return refused(err)
	}
	return cancelScratch(ctx, executor, checkpoint, scratch)
}

func cancelScratch(ctx context.Context, executor *gitcmd.Executor, checkpoint ConflictCheckpoint, scratch scratchWorktree) Result {
	id, err := randomHandle()
	if err != nil {
		return refused(err)
	}
	artifactID := cancelArtifactPrefix + id
	if err := scratch.storage.Mkdir(artifactID, 0o700); err != nil {
		return refused(fmt.Errorf("cannot create private conflict artifact"))
	}
	artifact, err := scratch.storage.OpenRoot(artifactID)
	if err != nil {
		return retainedContinue(scratch, "conflict artifact directory is unavailable")
	}
	defer artifact.Close()
	result := retainedContinue(scratch, "conflict preservation could not be verified")
	result.Preservation = &ConflictArtifact{ID: artifactID}
	manifest := cancelManifest{
		Schema: 1, Checkpoint: checkpoint,
		OriginalRef: checkpointPrefix + id + "-original",
		ScratchRef:  checkpointPrefix + id + "-scratch",
	}
	digest, err := captureConflictArchive(ctx, executor, scratch, artifact, manifest)
	if err != nil {
		result.Reason = "cannot preserve conflict before abort: " + err.Error()
		return result
	}
	result.Preservation.SHA256 = digest
	if err := pinCancelCommits(ctx, executor, manifest); err != nil {
		result.Reason = err.Error()
		return result
	}
	return abortPreservedConflict(ctx, executor, scratch, artifact, manifest, result)
}

func pinCancelCommits(ctx context.Context, executor *gitcmd.Executor, manifest cancelManifest) error {
	request := manifest.Checkpoint.Request
	for _, pin := range []struct {
		ref, oid string
	}{
		{manifest.OriginalRef, request.ExpectedTaskHEAD},
		{manifest.ScratchRef, manifest.Checkpoint.ScratchHEAD},
	} {
		if err := safeCheckpointSurface(request.CommonDir, strings.TrimPrefix(pin.ref, checkpointPrefix)); err != nil {
			return err
		}
		if _, err := run(ctx, executor, request.CanonicalWorktree, "-c", "core.fsync=reference",
			"update-ref", "--no-deref", pin.ref, pin.oid, strings.Repeat("0", len(pin.oid))); err != nil {
			return fmt.Errorf("conflict preservation commit pin could not be confirmed")
		}
		got, err := oid(ctx, executor, request.CanonicalWorktree, pin.ref)
		if err != nil || got != pin.oid {
			return fmt.Errorf("conflict preservation commit pin does not match")
		}
	}
	return nil
}

func abortPreservedConflict(ctx context.Context, executor *gitcmd.Executor, scratch scratchWorktree, artifact *os.Root, manifest cancelManifest, result Result) Result {
	checkpoint := manifest.Checkpoint
	if err := verifyRetainedRebase(ctx, executor, checkpoint, scratch); err != nil {
		result.Reason = err.Error()
		return result
	}
	current := sha256.New()
	if err := writeConflictArchive(ctx, executor, scratch, current, manifest); err != nil ||
		hex.EncodeToString(current.Sum(nil)) != result.Preservation.SHA256 {
		result.Reason = "conflict edits changed during preservation"
		return result
	}
	readback, err := archiveDigest(artifact)
	if err != nil || readback != result.Preservation.SHA256 || verifyArtifactPath(scratch.storage, artifact) != nil || scratch.verifyStorage() != nil {
		result.Reason = "conflict artifact or scratch changed before abort"
		return result
	}
	if _, err := run(ctx, executor, scratch.path, "-c", "core.attributesFile=/dev/null", "rebase", "--abort"); err != nil {
		result.Reason = "preserved scratch abort outcome is uncertain"
		return result
	}
	request := checkpoint.Request
	if err := verifyAbortOutcome(ctx, executor, checkpoint, scratch); err != nil {
		result.Reason = err.Error()
		return result
	}
	if !originalUnchanged(ctx, executor, request) || verifyArtifactPath(scratch.storage, artifact) != nil {
		result.Reason = "original state or preservation storage changed after abort"
		return result
	}
	result.Outcome, result.OriginalUnchanged = OutcomeCanceled, true
	result.Reason = "scratch aborted with a verified recovery artifact"
	return result
}

func verifyArtifactPath(parent, artifact *os.Root) error {
	info, err := artifact.Stat(".")
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
		return fmt.Errorf("conflict artifact directory identity is unavailable")
	}
	return verifyStoragePath(parent, filepath.Join(parent.Name(), filepath.Base(artifact.Name())), info)
}

func verifyAbortOutcome(ctx context.Context, executor *gitcmd.Executor, checkpoint ConflictCheckpoint, scratch scratchWorktree) error {
	if err := scratch.verifyStorage(); err != nil {
		return err
	}
	if err := verifyConflictScratch(ctx, executor, checkpoint.Request, scratch); err != nil {
		return err
	}
	head, err := oid(ctx, executor, scratch.path, "HEAD")
	if err != nil || head != checkpoint.Request.ExpectedTaskHEAD {
		return fmt.Errorf("scratch abort did not restore the original HEAD")
	}
	for _, state := range []string{"rebase-merge", "rebase-apply"} {
		if _, err := os.Lstat(filepath.Join(scratch.adminID, state)); !os.IsNotExist(err) {
			return fmt.Errorf("scratch abort did not clear rebase state")
		}
	}
	if err := verifyStagedScratch(ctx, executor, scratch.path); err != nil {
		return fmt.Errorf("scratch abort left unverified or residual files: %w", err)
	}
	if _, err := run(ctx, executor, scratch.path, "diff", "--cached", "--quiet", "--no-ext-diff", "--no-textconv"); err != nil {
		return fmt.Errorf("scratch abort did not restore a clean index")
	}
	return nil
}
