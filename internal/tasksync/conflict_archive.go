// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package tasksync

import (
	"archive/tar"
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
	"path/filepath"
	"strconv"
	"strings"

	"github.com/gizzahub/gzh-cli-gitforge/internal/gitcmd"
)

const (
	cancelArchiveLimit = 256 << 20
	cancelArchiveName  = "checkpoint.tar"
)

// ConflictArtifact identifies durable private data under the approved storage.
// The ID is the storage-relative directory name. Its contents remain owned
// by the caller even after a successful rebase abort.
type ConflictArtifact struct {
	ID     string
	SHA256 string
}

type cancelManifest struct {
	Schema      int
	Checkpoint  ConflictCheckpoint
	OriginalRef string
	ScratchRef  string
}

func captureConflictArchive(ctx context.Context, executor *gitcmd.Executor, scratch scratchWorktree, artifact *os.Root, manifest cancelManifest) (string, error) {
	file, err := artifact.OpenFile(cancelArchiveName, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	defer file.Close()

	digest := sha256.New()
	if err := writeConflictArchive(ctx, executor, scratch, io.MultiWriter(file, digest), manifest); err != nil {
		return "", err
	}
	if err := file.Sync(); err != nil {
		return "", err
	}
	expected := hex.EncodeToString(digest.Sum(nil))
	readback, err := archiveDigest(artifact)
	if err != nil || readback != expected {
		return "", fmt.Errorf("conflict archive readback could not be verified")
	}
	for _, directory := range []*os.Root{artifact, scratch.storage} {
		if err := syncRoot(directory); err != nil {
			return "", err
		}
	}
	return expected, nil
}

func syncRoot(root *os.Root) error {
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}

func archiveDigest(artifact *os.Root) (string, error) {
	file, err := artifact.Open(cancelArchiveName)
	if err != nil {
		return "", err
	}
	defer file.Close()
	digest := sha256.New()
	size, err := io.Copy(digest, io.LimitReader(file, cancelArchiveLimit+1))
	if err != nil || size > cancelArchiveLimit {
		return "", fmt.Errorf("conflict archive cannot be read or exceeds its size limit")
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}

type conflictArchive struct {
	tar       *tar.Writer
	budget    *archiveBudget
	oidLength int
}

type archiveBudget struct {
	writer    io.Writer
	remaining int64
}

func (budget *archiveBudget) Write(data []byte) (int, error) {
	if int64(len(data)) > budget.remaining {
		return 0, fmt.Errorf("conflict archive exceeds its size limit")
	}
	n, err := budget.writer.Write(data)
	budget.remaining -= int64(n)
	return n, err
}

func writeConflictArchive(ctx context.Context, executor *gitcmd.Executor, scratch scratchWorktree, writer io.Writer, manifest cancelManifest) error {
	if err := scratch.verifyStorage(); err != nil {
		return err
	}
	budget := &archiveBudget{writer: writer, remaining: cancelArchiveLimit}
	tw := tar.NewWriter(budget)
	archive := conflictArchive{tar: tw, budget: budget, oidLength: len(manifest.Checkpoint.Request.ExpectedTaskHEAD)}
	manifestJSON, err := json.Marshal(manifest)
	if err != nil {
		return err
	}
	if err := archive.writeEntry("checkpoint.json", 0o600, int64(len(manifestJSON)), strings.NewReader(string(manifestJSON))); err != nil {
		return err
	}
	if err := archive.writeScratch(ctx, scratch); err != nil {
		return err
	}
	if err := archive.writeIndexObjects(ctx, executor, scratch); err != nil {
		return err
	}
	return tw.Close()
}

func (archive *conflictArchive) writeScratch(ctx context.Context, scratch scratchWorktree) error {
	root, err := scratch.storage.OpenRoot(filepath.Join(filepath.Base(scratch.root), "worktree"))
	if err != nil {
		return err
	}
	defer root.Close()
	admin, err := os.OpenRoot(scratch.adminID)
	if err != nil {
		return err
	}
	defer admin.Close()
	if err := archive.walk(ctx, root, ".", "worktree", true); err != nil {
		return err
	}
	if err := archive.writeFile(admin, "index", "git/index"); err != nil {
		return err
	}
	return archive.walk(ctx, admin, "rebase-merge", "git", false)
}

func (archive *conflictArchive) walk(ctx context.Context, root *os.Root, start, prefix string, skipGit bool) error {
	return fs.WalkDir(root.FS(), start, func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if skipGit && name == ".git" {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		target := path.Join(prefix, name)
		if !entry.IsDir() {
			return archive.writeFile(root, name, target)
		}
		info, err := root.Lstat(name)
		if err != nil || !info.IsDir() {
			return fmt.Errorf("conflict archive directory identity changed")
		}
		return archive.writeValidatedHeader(&tar.Header{Name: target, Mode: int64(info.Mode().Perm()), Typeflag: tar.TypeDir})
	})
}

func (archive *conflictArchive) writeFile(root *os.Root, name, target string) error {
	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0 {
		return fmt.Errorf("conflict archive requires regular files and directories")
	}
	file, err := root.Open(name)
	if err != nil {
		return err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) || info.Size() != opened.Size() {
		return fmt.Errorf("conflict archive file changed before it could be read")
	}
	return archive.writeEntry(target, info.Mode().Perm(), info.Size(), file)
}

func (archive *conflictArchive) writeEntry(name string, mode os.FileMode, size int64, content io.Reader) error {
	if err := archive.writeHeader(name, mode, size); err != nil {
		return err
	}
	written, err := io.Copy(archive.tar, io.LimitReader(content, size+1))
	if err != nil || written != size {
		return fmt.Errorf("conflict archive content changed or could not be written")
	}
	return nil
}

func (archive *conflictArchive) writeHeader(name string, mode os.FileMode, size int64) error {
	if size < 0 || size > archive.budget.remaining {
		return fmt.Errorf("conflict archive exceeds its size limit")
	}
	return archive.writeValidatedHeader(&tar.Header{Name: name, Mode: int64(mode), Size: size, Typeflag: tar.TypeReg})
}

func (archive *conflictArchive) writeValidatedHeader(header *tar.Header) error {
	if !validRestoreEntry(header, archive.oidLength) {
		return fmt.Errorf("conflict archive path cannot be restored")
	}
	return archive.tar.WriteHeader(header)
}

func (archive *conflictArchive) writeIndexObjects(ctx context.Context, executor *gitcmd.Executor, scratch scratchWorktree) error {
	shared, err := output(ctx, executor, scratch.path, "rev-parse", "--shared-index-path")
	if err != nil || shared != "" {
		return fmt.Errorf("conflict archive cannot preserve a split index")
	}
	changed, err := output(ctx, executor, scratch.path, "diff", "--cached", "--no-renames", "--no-ext-diff", "--no-textconv", "--ignore-submodules=none", "--name-only", "-z", "HEAD")
	if err != nil {
		return err
	}
	changedPaths := make(map[string]bool)
	for name := range strings.SplitSeq(strings.TrimSuffix(changed, "\x00"), "\x00") {
		changedPaths[name] = true
	}
	index, err := output(ctx, executor, scratch.path, "ls-files", "--stage", "--sparse", "-z")
	if err != nil {
		return err
	}
	resolutionUndo, err := output(ctx, executor, scratch.path, "ls-files", "--resolve-undo", "-z")
	if err != nil {
		return err
	}
	objects := make(map[string]bool)
	for record := range strings.SplitSeq(index+resolutionUndo, "\x00") {
		if record == "" {
			continue
		}
		header, name, ok := strings.Cut(record, "\t")
		fields := strings.Fields(header)
		if !ok || len(fields) != 3 || fields[0] == "040000" || !validOID(fields[1]) {
			return fmt.Errorf("conflict archive cannot interpret the index")
		}
		object := fields[1]
		if (fields[2] == "0" && !changedPaths[name]) || objects[object] {
			continue
		}
		if err := archive.writeIndexBlob(ctx, executor, scratch.path, object); err != nil {
			return err
		}
		objects[object] = true
	}
	return nil
}

func (archive *conflictArchive) writeIndexBlob(ctx context.Context, executor *gitcmd.Executor, worktree, object string) error {
	length, err := output(ctx, executor, worktree, "cat-file", "-s", object)
	if err != nil {
		return err
	}
	size, err := strconv.ParseInt(length, 10, 64)
	if err != nil {
		return fmt.Errorf("conflict archive index object length cannot be read")
	}
	if err := archive.writeHeader("objects/"+object, 0o600, size); err != nil {
		return err
	}
	result, overflow, err := executor.StreamWithOutputLimitCleanEnv(ctx, worktree, cleanEnv(), archive.tar, max(size, 1),
		guardedGitArgs("cat-file", "blob", object)...)
	if err != nil || overflow || result == nil || result.ExitCode != 0 || ctx.Err() != nil {
		return fmt.Errorf("conflict archive cannot stream a changed index object")
	}
	return archive.tar.Flush()
}
