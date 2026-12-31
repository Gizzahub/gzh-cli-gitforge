// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package fetchblock

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time { return c.t }

func newBlock(t *testing.T) (*Block, string, *fakeClock) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "blocks")
	clock := &fakeClock{t: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
	b, err := start(root, clock.now)
	if err != nil {
		t.Fatal(err)
	}
	return b, root, clock
}

func TestBlockReusesOnlyRecordedRepositories(t *testing.T) {
	b, root, clock := newBlock(t)
	repo, other := t.TempDir(), t.TempDir()
	if err := b.RecordFetch(repo, clock.t); err != nil {
		t.Fatal(err)
	}

	child := open(root, b.id, clock.now)
	if child == nil {
		t.Fatal("a process inside the block does not see it")
	}
	if at, ok := child.FetchedAt(repo); !ok || !at.Equal(clock.t) {
		t.Errorf("recorded repository: got %v, %v", at, ok)
	}
	if _, ok := child.FetchedAt(other); ok {
		t.Error("a repository that was not fetched is reported as fetched")
	}

	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(repo, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, ok := child.FetchedAt(link); !ok {
		t.Error("the same repository through a symlink is not recognized")
	}
}

func TestBlockExpiresFiveMinutesAfterStart(t *testing.T) {
	b, root, clock := newBlock(t)
	repo := t.TempDir()

	clock.t = clock.t.Add(Lifetime)
	if err := b.RecordFetch(repo, clock.t); err != nil {
		t.Fatal(err)
	}
	if _, ok := b.FetchedAt(repo); !ok {
		t.Error("expired at exactly the lifetime")
	}

	// The record is one second old here; only the age of the block counts.
	clock.t = clock.t.Add(time.Second)
	if _, ok := b.FetchedAt(repo); ok {
		t.Error("reused after the lifetime of the block")
	}
	if open(root, b.id, clock.now) != nil {
		t.Error("an expired block can still be opened")
	}
}

func TestBlockClockMovedBack(t *testing.T) {
	b, root, clock := newBlock(t)
	repo := t.TempDir()
	if err := b.RecordFetch(repo, clock.t); err != nil {
		t.Fatal(err)
	}
	clock.t = clock.t.Add(-time.Second)
	if _, ok := b.FetchedAt(repo); ok || open(root, b.id, clock.now) != nil {
		t.Error("reused although the clock is before the start of the block")
	}
}

func TestEndedBlockIsNotRevived(t *testing.T) {
	b, root, clock := newBlock(t)
	repo := t.TempDir()
	child := open(root, b.id, clock.now)
	if err := child.RecordFetch(repo, clock.t); err != nil {
		t.Fatal(err)
	}
	if err := b.End(); err != nil {
		t.Fatal(err)
	}
	if _, ok := child.FetchedAt(repo); ok {
		t.Error("reused after the block ended")
	}
	if err := child.RecordFetch(repo, clock.t); err != nil {
		t.Errorf("recording in an ended block: %v", err)
	}
	if _, err := os.Stat(b.dir); !os.IsNotExist(err) {
		t.Errorf("block directory still exists: %v", err)
	}
}

func TestOpenRejectsUnusableState(t *testing.T) {
	b, root, clock := newBlock(t)
	for _, id := range []string{"", "..", "../" + b.id, strings.Repeat("A", 32), b.id + "0", strings.Repeat("0", 32)} {
		if open(root, id, clock.now) != nil {
			t.Errorf("opened block %q", id)
		}
	}
	if err := os.WriteFile(filepath.Join(b.dir, metaFileName), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if open(root, b.id, clock.now) != nil {
		t.Error("opened a block with corrupt metadata")
	}
}

func TestStartRemovesExpiredBlocksOnly(t *testing.T) {
	old, root, clock := newBlock(t)
	clock.t = clock.t.Add(Lifetime)
	live, err := start(root, clock.now)
	if err != nil {
		t.Fatal(err)
	}
	unrelated := filepath.Join(root, "unrelated")
	if err := os.Mkdir(unrelated, 0o700); err != nil {
		t.Fatal(err)
	}

	clock.t = clock.t.Add(time.Second)
	if _, err := start(root, clock.now); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old.dir); !os.IsNotExist(err) {
		t.Error("the expired block was not removed")
	}
	for _, dir := range []string{live.dir, unrelated} {
		if _, err := os.Stat(dir); err != nil {
			t.Errorf("removed %s: %v", dir, err)
		}
	}
}

func TestConcurrentRecords(t *testing.T) {
	b, _, clock := newBlock(t)
	repos := make([]string, 20)
	var wg sync.WaitGroup
	for i := range repos {
		repos[i] = t.TempDir()
		for range 3 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if err := b.RecordFetch(repos[i], clock.t); err != nil {
					t.Error(err)
				}
			}()
		}
	}
	wg.Wait()
	for _, repo := range repos {
		if _, ok := b.FetchedAt(repo); !ok {
			t.Errorf("record of %s is missing", repo)
		}
	}
}
