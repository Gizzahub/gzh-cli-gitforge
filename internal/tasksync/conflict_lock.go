// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package tasksync

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/gizzahub/gzh-cli-gitforge/internal/filelock"
)

var errCheckpointBusy = errors.New("conflict checkpoint is in use")

// lockOperation serializes cooperating recovery processes for this scratch
// directory. Its lock stays at a stable name across process exits.
func (scratch scratchWorktree) lockOperation() (*os.File, error) {
	if err := scratch.verifyStorage(); err != nil {
		return nil, err
	}
	root, err := scratch.storage.OpenRoot(filepath.Base(scratch.root))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	info, err := root.Stat(".")
	if err != nil || !os.SameFile(scratch.rootInfo, info) {
		return nil, fmt.Errorf("conflict scratch identity changed before locking")
	}
	const name = ".recovery.lock"
	if err := safeExistingPath(scratch.root, name, false); err != nil {
		return nil, err
	}
	file, err := root.OpenFile(name, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	locked, err := filelock.Try(file)
	if err != nil || !locked {
		_ = file.Close()
		if err != nil {
			return nil, err
		}
		return nil, errCheckpointBusy
	}
	actual, err := file.Stat()
	listed, listErr := root.Lstat(name)
	if err != nil || listErr != nil || !listed.Mode().IsRegular() || listed.Mode().Perm() != 0o600 || !os.SameFile(actual, listed) {
		_ = file.Close()
		return nil, fmt.Errorf("conflict checkpoint lock identity or mode differs")
	}
	if err := scratch.verifyStorage(); err != nil {
		_ = file.Close()
		return nil, err
	}
	return file, nil
}
