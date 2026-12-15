// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package integrate

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// lockCIReclaim excludes DVA runs holding a shared lock on the linked
// worktree. Keep the lock across sibling and worktree removal.
func lockCIReclaim(path string) (func(), error) {
	if !filepath.IsAbs(path) {
		return nil, errors.New("CI reclaim worktree path is not absolute")
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, fmt.Errorf("inspect CI reclaim worktree: %w", err)
	}
	if !info.IsDir() {
		return nil, errors.New("CI reclaim worktree is not a directory")
	}
	f, err := os.Open(path) // #nosec G304 -- worktree path is supplied by Git's worktree inventory and checked above
	if err != nil {
		return nil, fmt.Errorf("open CI reclaim worktree: %w", err)
	}
	if err := tryCIReclaimLock(f); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("CI worktree is in use or cannot be locked: %w", err)
	}
	// Closing the descriptor releases its kernel lock.
	release := func() { _ = f.Close() }
	opened, err := f.Stat()
	if err != nil {
		release()
		return nil, fmt.Errorf("inspect opened CI reclaim worktree: %w", err)
	}
	current, err := os.Lstat(path)
	if err != nil || !current.IsDir() || !os.SameFile(info, opened) || !os.SameFile(opened, current) {
		release()
		return nil, errors.New("CI reclaim worktree changed while acquiring its lock")
	}
	return release, nil
}
