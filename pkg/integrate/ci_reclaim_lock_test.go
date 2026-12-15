//go:build darwin || linux || freebsd || openbsd || netbsd || dragonfly

// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package integrate

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestCIReclaimBlocksSharedWorktreeAndReleases(t *testing.T) {
	path := t.TempDir()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	var out ReclaimResult
	if releaseAndRemoveTask(context.Background(), gitRepo{}, "", path, &out) || len(out.Failed) != 1 ||
		!strings.Contains(out.Failed[0], "CI worktree") {
		t.Fatalf("reclaim did not preserve busy worktree: %+v", out)
	}
	if _, err = os.Stat(path); err != nil {
		t.Fatalf("busy worktree disappeared: %v", err)
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	release, err := lockCIReclaim(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); err == nil {
		t.Fatal("CI acquired a shared lock during reclaim")
	}
	release()
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); err != nil {
		t.Fatalf("CI could not resume after reclaim lock release: %v", err)
	}
}

func TestCIReclaimRejectsSymlinkAndRelativePath(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{link, "relative", filepath.Join(dir, "missing")} {
		if release, err := lockCIReclaim(path); err == nil {
			release()
			t.Fatalf("accepted unsafe path %q", path)
		}
	}
}
