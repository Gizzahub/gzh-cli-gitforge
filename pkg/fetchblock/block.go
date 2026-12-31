// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

// Package fetchblock remembers which repositories were fetched inside a block
// the caller declared, so that status commands in the same block need not
// contact the remotes again.
//
// The fetched refs themselves already live in each repository. A block stores
// only the time of each successful fetch, one file per repository, in a
// directory that is removed when the block ends.
package fetchblock

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/gizzahub/gzh-cli-gitforge/pkg/config"
)

const (
	// EnvVar carries the block ID to the processes started inside the block.
	EnvVar = "GZ_GIT_BLOCK"

	// Lifetime is how long fetch results are reused, counted from the start of
	// the block. Later use does not extend it.
	Lifetime = 5 * time.Minute

	blocksDirName = "blocks"
	metaFileName  = "block.json"
)

// The ID names a directory under the state directory. It comes back from the
// environment, so nothing but this exact form is accepted.
var validID = regexp.MustCompile(`^[0-9a-f]{32}$`)

// Block is one declared block. Its methods are safe for concurrent use, also
// by several processes.
type Block struct {
	id      string
	dir     string
	started time.Time
	now     func() time.Time
}

type blockMeta struct {
	StartedAt time.Time `json:"started_at"`
}

type fetchRecord struct {
	Path      string    `json:"path"`
	FetchedAt time.Time `json:"fetched_at"`
}

// Start declares a new block and removes what blocks that could not clean up
// after themselves left behind. The caller must call End.
func Start() (*Block, error) {
	root, err := blocksRoot()
	if err != nil {
		return nil, err
	}
	return start(root, time.Now)
}

// Current returns the block this process runs in. It returns nil outside a
// block, and also when the named block has ended, expired or is unreadable:
// the caller then fetches as it does without a block.
func Current() *Block {
	id := os.Getenv(EnvVar)
	if id == "" {
		return nil
	}
	root, err := blocksRoot()
	if err != nil {
		return nil
	}
	return open(root, id, time.Now)
}

func blocksRoot() (string, error) {
	paths, err := config.NewPaths()
	if err != nil {
		return "", err
	}
	return filepath.Join(paths.StateDir, blocksDirName), nil
}

func start(root string, now func() time.Time) (*Block, error) {
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, fmt.Errorf("create block state directory: %w", err)
	}
	sweep(root, now)

	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, fmt.Errorf("create block ID: %w", err)
	}
	b := &Block{id: hex.EncodeToString(raw[:]), started: now(), now: now}
	b.dir = filepath.Join(root, b.id)
	if err := os.Mkdir(b.dir, 0o700); err != nil {
		return nil, fmt.Errorf("create block state: %w", err)
	}
	if err := writeJSON(b.dir, metaFileName, blockMeta{StartedAt: b.started}); err != nil {
		_ = os.RemoveAll(b.dir)
		return nil, fmt.Errorf("create block state: %w", err)
	}
	return b, nil
}

func open(root, id string, now func() time.Time) *Block {
	if !validID.MatchString(id) {
		return nil
	}
	dir := filepath.Join(root, id)
	var meta blockMeta
	if err := readJSON(filepath.Join(dir, metaFileName), &meta); err != nil {
		return nil
	}
	b := &Block{id: id, dir: dir, started: meta.StartedAt, now: now}
	if !b.active() {
		return nil
	}
	return b
}

// sweep removes expired block directories. A directory without readable
// metadata may belong to a block that is just starting, so its own age decides.
func sweep(root string, now func() time.Time) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !entry.IsDir() || !validID.MatchString(entry.Name()) {
			continue
		}
		dir := filepath.Join(root, entry.Name())
		var meta blockMeta
		if err := readJSON(filepath.Join(dir, metaFileName), &meta); err != nil {
			info, statErr := entry.Info()
			if statErr != nil {
				continue
			}
			meta.StartedAt = info.ModTime()
		}
		if now().Sub(meta.StartedAt) > Lifetime {
			_ = os.RemoveAll(dir)
		}
	}
}

// Env returns the environment entry that places a child process in the block.
func (b *Block) Env() string { return EnvVar + "=" + b.id }

// End ends the block. Processes that still run inside it fetch again.
func (b *Block) End() error {
	// The metadata goes first: without it no process can reuse a record, even
	// if a record written at this moment keeps the directory alive.
	_ = os.Remove(filepath.Join(b.dir, metaFileName))
	if err := os.RemoveAll(b.dir); err != nil {
		return fmt.Errorf("remove block state: %w", err)
	}
	return nil
}

// active reports whether results may still be reused. A clock that went back
// past the start says nothing about the age, so it counts as expired.
func (b *Block) active() bool {
	age := b.now().Sub(b.started)
	return age >= 0 && age <= Lifetime
}

// FetchedAt returns when the repository was last fetched inside this block.
func (b *Block) FetchedAt(repoPath string) (time.Time, bool) {
	if !b.active() {
		return time.Time{}, false
	}
	// Another process may have ended the block since it was opened.
	if _, err := os.Stat(filepath.Join(b.dir, metaFileName)); err != nil {
		return time.Time{}, false
	}
	key, err := canonicalPath(repoPath)
	if err != nil {
		return time.Time{}, false
	}
	var record fetchRecord
	if err := readJSON(filepath.Join(b.dir, recordName(key)), &record); err != nil {
		return time.Time{}, false
	}
	if record.Path != key || record.FetchedAt.Before(b.started) || record.FetchedAt.After(b.now()) {
		return time.Time{}, false
	}
	return record.FetchedAt, true
}

// RecordFetch remembers that every remote of the repository was fetched
// successfully by a fetch that began at the given time. In an ended or expired
// block it does nothing; it never brings a block back.
func (b *Block) RecordFetch(repoPath string, at time.Time) error {
	if !b.active() {
		return nil
	}
	key, err := canonicalPath(repoPath)
	if err != nil {
		return err
	}
	err = writeJSON(b.dir, recordName(key), fetchRecord{Path: key, FetchedAt: at})
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

func canonicalPath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(abs)
}

func recordName(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:]) + ".json"
}

func readJSON(path string, v any) error {
	data, err := os.ReadFile(path) // #nosec G304 G703 -- fixed names inside the block state directory.
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}

// writeJSON replaces the file in one step, so that a concurrent reader sees
// either the old or the new content. It does not create dir.
func writeJSON(dir, name string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	_, err = tmp.Write(data)
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), filepath.Join(dir, name))
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}
	return err
}
