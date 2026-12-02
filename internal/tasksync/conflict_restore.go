// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package tasksync

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
)

// ConflictRestorePlan summarizes a verified artifact without exposing its
// private filenames or data. The caller must bind approval to the plan.
type ConflictRestorePlan struct {
	Artifact ConflictArtifact
	Files    int
	Bytes    int64
}

// ConflictRestoreResult identifies the fresh, private output directory. An
// incomplete result can contain partial files and needs caller reconciliation.
type ConflictRestoreResult struct {
	ID       string
	Complete bool
}

// PreviewConflictRestore reads the caller's pinned artifact and verifies its
// archive, checkpoint and live commit pins without writing any state.
func PreviewConflictRestore(ctx context.Context, checkpoint ConflictCheckpoint, storagePath string, artifact ConflictArtifact) (ConflictRestorePlan, error) {
	storage, err := openRestoreStorage(checkpoint.Request, storagePath)
	if err != nil {
		return ConflictRestorePlan{}, err
	}
	defer storage.Close()
	return inspectRestore(ctx, storage, checkpoint, artifact, nil)
}

// RestoreConflictArtifact materializes an approved preview into a new private
// output directory. It does not attach an index, run a rebase or update refs.
func RestoreConflictArtifact(ctx context.Context, checkpoint ConflictCheckpoint, storagePath string, plan ConflictRestorePlan) (ConflictRestoreResult, error) {
	storage, err := openRestoreStorage(checkpoint.Request, storagePath)
	if err != nil {
		return ConflictRestoreResult{}, err
	}
	defer storage.Close()
	actual, err := inspectRestore(ctx, storage, checkpoint, plan.Artifact, nil)
	if err != nil {
		return ConflictRestoreResult{}, err
	}
	if actual != plan {
		return ConflictRestoreResult{}, fmt.Errorf("approved conflict restore preview differs")
	}
	handle, err := randomHandle()
	if err != nil {
		return ConflictRestoreResult{}, err
	}
	result := ConflictRestoreResult{ID: "gzh-task-sync-restored-" + handle}
	if err := storage.Mkdir(result.ID, 0o700); err != nil {
		return ConflictRestoreResult{}, err
	}
	destination, err := storage.OpenRoot(result.ID)
	if err != nil {
		return result, err
	}
	defer destination.Close()
	if err := verifyArtifactPath(storage, destination); err != nil {
		return result, err
	}
	for _, name := range []string{"git", "objects"} {
		if err := destination.Mkdir(name, 0o700); err != nil {
			return result, err
		}
	}
	if _, err := inspectRestore(ctx, storage, checkpoint, plan.Artifact, destination); err != nil {
		return result, err
	}
	if err := syncRoot(destination); err != nil {
		return result, err
	}
	if err := syncRoot(storage); err != nil {
		return result, err
	}
	if err := verifyArtifactPath(storage, destination); err != nil {
		return result, err
	}
	result.Complete = true
	return result, nil
}

func openRestoreStorage(request Request, storagePath string) (*os.Root, error) {
	// The task worktree may have been reclaimed while the artifact and commit
	// pins are still intentionally retained.
	if _, err := os.Lstat(request.TaskWorktree); errors.Is(err, fs.ErrNotExist) {
		request.TaskWorktree = request.CanonicalWorktree
	} else if err != nil {
		return nil, err
	}
	for _, dir := range []string{request.CanonicalWorktree, request.CommonDir, request.TaskWorktree} {
		if err := safeWorktreePath(dir); err != nil {
			return nil, err
		}
	}
	return openConflictStorage(request, storagePath)
}

func inspectRestore(ctx context.Context, storage *os.Root, checkpoint ConflictCheckpoint, artifact ConflictArtifact, destination *os.Root) (ConflictRestorePlan, error) {
	handle, ok := strings.CutPrefix(artifact.ID, cancelArtifactPrefix)
	if !ok || len(handle) != 32 || !hexOnly(handle) || len(artifact.SHA256) != 64 || !hexOnly(artifact.SHA256) {
		return ConflictRestorePlan{}, fmt.Errorf("invalid conflict artifact identity")
	}
	manifest := cancelManifest{
		Schema: 1, Checkpoint: checkpoint,
		OriginalRef: checkpointPrefix + handle + "-original",
		ScratchRef:  checkpointPrefix + handle + "-scratch",
	}
	if err := verifyRestorePins(ctx, manifest); err != nil {
		return ConflictRestorePlan{}, err
	}
	source, err := storage.OpenRoot(artifact.ID)
	if err != nil {
		return ConflictRestorePlan{}, err
	}
	defer source.Close()
	if err := verifyArtifactPath(storage, source); err != nil {
		return ConflictRestorePlan{}, err
	}
	plan, err := readRestoreArchive(ctx, source, artifact, manifest, destination)
	if err != nil {
		return ConflictRestorePlan{}, err
	}
	if err := verifyArtifactPath(storage, source); err != nil {
		return ConflictRestorePlan{}, err
	}
	if err := verifyRestorePins(ctx, manifest); err != nil {
		return ConflictRestorePlan{}, err
	}
	return plan, nil
}

func verifyRestorePins(ctx context.Context, manifest cancelManifest) error {
	request := manifest.Checkpoint.Request
	executor, err := newExecutor()
	if err != nil {
		return err
	}
	common, err := output(ctx, executor, request.CanonicalWorktree, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil || common != request.CommonDir {
		return fmt.Errorf("restore repository differs from the recorded common directory")
	}
	top, err := output(ctx, executor, request.CanonicalWorktree, "rev-parse", "--show-toplevel")
	if err != nil || top != request.CanonicalWorktree {
		return fmt.Errorf("restore repository differs from the recorded checkout")
	}
	for _, pin := range []struct {
		ref, expected string
	}{
		{manifest.OriginalRef, request.ExpectedTaskHEAD},
		{manifest.ScratchRef, manifest.Checkpoint.ScratchHEAD},
	} {
		if err := safeCheckpointSurface(request.CommonDir, strings.TrimPrefix(pin.ref, checkpointPrefix)); err != nil {
			return err
		}
		got, err := oid(ctx, executor, request.CanonicalWorktree, pin.ref)
		if err != nil || got != pin.expected {
			return fmt.Errorf("conflict artifact commit pin differs or is unavailable")
		}
	}
	return nil
}

func readRestoreArchive(ctx context.Context, source *os.Root, artifact ConflictArtifact, manifest cancelManifest, destination *os.Root) (ConflictRestorePlan, error) {
	info, err := source.Lstat(cancelArchiveName)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 || info.Size() > cancelArchiveLimit {
		return ConflictRestorePlan{}, fmt.Errorf("conflict archive is unavailable or unsafe")
	}
	file, err := source.Open(cancelArchiveName)
	if err != nil {
		return ConflictRestorePlan{}, err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) || opened.Size() != info.Size() {
		return ConflictRestorePlan{}, fmt.Errorf("conflict archive identity changed")
	}

	expectedManifest, err := json.Marshal(manifest)
	if err != nil {
		return ConflictRestorePlan{}, err
	}
	digest := sha256.New()
	limited := &io.LimitedReader{R: file, N: cancelArchiveLimit + 1}
	stream := io.TeeReader(limited, digest)
	reader := tar.NewReader(stream)
	contents := restoreContents{
		destination: destination, directories: map[string]bool{"git": true, "objects": true},
		files: make(map[string]bool), expectedManifest: expectedManifest, oidLength: len(manifest.Checkpoint.Request.ExpectedTaskHEAD),
		plan: ConflictRestorePlan{Artifact: artifact},
	}
	if err := contents.read(ctx, reader); err != nil {
		return ConflictRestorePlan{}, err
	}
	if _, err := io.Copy(io.Discard, stream); err != nil || limited.N <= 0 || hex.EncodeToString(digest.Sum(nil)) != artifact.SHA256 {
		return ConflictRestorePlan{}, fmt.Errorf("conflict archive digest differs or cannot be verified")
	}
	if err := contents.syncDirectories(); err != nil {
		return ConflictRestorePlan{}, err
	}
	return contents.plan, nil
}

type restoreContents struct {
	destination      *os.Root
	directories      map[string]bool
	files            map[string]bool
	expectedManifest []byte
	oidLength        int
	plan             ConflictRestorePlan
}

func (contents *restoreContents) syncDirectories() error {
	if contents.destination == nil {
		return nil
	}
	for name := range contents.directories {
		dir, err := contents.destination.Open(name)
		if err != nil {
			return err
		}
		if err := errors.Join(dir.Sync(), dir.Close()); err != nil {
			return err
		}
	}
	return nil
}

func (contents *restoreContents) read(ctx context.Context, reader *tar.Reader) error {
	first := true
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if first {
			if header.Name != "checkpoint.json" {
				return fmt.Errorf("conflict archive must begin with its manifest")
			}
			first = false
		}
		if err := contents.readEntry(reader, header); err != nil {
			return err
		}
	}
	if !contents.directories["worktree"] || !contents.directories["git/rebase-merge"] {
		return fmt.Errorf("conflict archive worktree or rebase directory is missing")
	}
	for _, name := range []string{"checkpoint.json", "git/index", "git/rebase-merge/onto", "git/rebase-merge/orig-head"} {
		if !contents.files[name] {
			return fmt.Errorf("conflict archive is missing required data")
		}
	}
	return nil
}

func (contents *restoreContents) readEntry(stream io.Reader, header *tar.Header) error {
	name := header.Name
	if !validRestoreEntry(header, contents.oidLength) || contents.directories[name] || contents.files[name] {
		return fmt.Errorf("conflict archive has an unsupported or duplicate path")
	}
	if parent := path.Dir(name); parent != "." && !contents.directories[parent] {
		return fmt.Errorf("conflict archive entry precedes its directory")
	}
	if header.Typeflag == tar.TypeDir {
		contents.directories[name] = true
		if contents.destination != nil {
			return contents.destination.Mkdir(name, 0o700)
		}
		return nil
	}
	if name == "checkpoint.json" {
		if header.Size != int64(len(contents.expectedManifest)) {
			return fmt.Errorf("conflict archive manifest differs from the recorded checkpoint")
		}
		data, err := io.ReadAll(io.LimitReader(stream, header.Size))
		if err != nil || !bytes.Equal(data, contents.expectedManifest) {
			return fmt.Errorf("conflict archive manifest differs from the recorded checkpoint")
		}
		stream = bytes.NewReader(data)
	}
	if err := contents.copyFile(stream, header); err != nil {
		return err
	}
	contents.files[name] = true
	contents.plan.Files++
	contents.plan.Bytes += header.Size
	return nil
}

func (contents *restoreContents) copyFile(stream io.Reader, header *tar.Header) error {
	if contents.destination == nil {
		_, err := io.CopyN(io.Discard, stream, header.Size)
		return err
	}
	file, err := contents.destination.OpenFile(header.Name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, copyErr := io.CopyN(file, stream, header.Size)
	if copyErr != nil {
		return errors.Join(copyErr, file.Close())
	}
	// Metadata stays inert and private. Worktree regular-file modes are restored.
	mode := os.FileMode(0o600)
	if strings.HasPrefix(header.Name, "worktree/") {
		mode = header.FileInfo().Mode().Perm()
	}
	return errors.Join(file.Chmod(mode), file.Sync(), file.Close())
}

func validRestoreEntry(header *tar.Header, oidLength int) bool {
	name := header.Name
	if !fs.ValidPath(name) || name == "." || strings.ContainsAny(name, "\\\x00\r\n") ||
		header.Mode < 0 || header.Mode > 0o777 || header.Size < 0 || header.Size > cancelArchiveLimit ||
		(header.Typeflag != tar.TypeDir && header.Typeflag != tar.TypeReg) || header.Linkname != "" {
		return false
	}
	if header.Typeflag == tar.TypeDir && header.Size != 0 {
		return false
	}
	for part := range strings.SplitSeq(name, "/") {
		if strings.EqualFold(part, ".git") {
			return false
		}
	}
	switch {
	case name == "checkpoint.json" || name == "git/index":
		return header.Typeflag == tar.TypeReg
	case name == "worktree" || name == "git/rebase-merge":
		return header.Typeflag == tar.TypeDir
	case strings.HasPrefix(name, "worktree/"):
		return true
	case path.Dir(name) == "git/rebase-merge":
		return header.Typeflag == tar.TypeReg
	case path.Dir(name) == "objects":
		object := path.Base(name)
		return header.Typeflag == tar.TypeReg && validOID(object) && len(object) == oidLength
	default:
		return false
	}
}
