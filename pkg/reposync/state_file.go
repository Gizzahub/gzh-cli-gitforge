// Copyright (c) 2025 Gizzahub
// SPDX-License-Identifier: MIT

package reposync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/gizzahub/gzh-cli-gitforge/internal/gitcmd"
)

// FileStateStore persists run state to a JSON file for resume/audit. It writes
// no credentials, so a loaded RepoSpec cannot be used to clone.
type FileStateStore struct {
	path string
	mu   sync.Mutex
}

// NewFileStateStore creates a new file-backed state store.
func NewFileStateStore(path string) *FileStateStore {
	return &FileStateStore{
		path: filepath.Clean(path),
	}
}

// Save writes state to disk atomically.
func (s *FileStateStore) Save(ctx context.Context, state RunState) error {
	if s.path == "" {
		return errors.New("state file path is empty")
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if err := os.MkdirAll(filepath.Dir(s.path), 0o750); err != nil {
		return fmt.Errorf("create state dir: %w", err)
	}

	data, err := json.MarshalIndent(withoutCredentials(state), "", "  ")
	if err != nil {
		return fmt.Errorf("marshal state: %w", err)
	}

	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return fmt.Errorf("write temp state: %w", err)
	}

	if err := os.Rename(tmp, s.path); err != nil {
		return fmt.Errorf("move state file: %w", err)
	}

	return nil
}

// withoutCredentials returns a copy of the state that is safe to write to disk.
// It names the fields to keep, so that a field added later is not written until
// someone has decided that it holds no secret. TargetPath stays exact because
// resume matches repositories by it.
func withoutCredentials(state RunState) RunState {
	safe := RunState{Items: make([]RunStateItem, 0, len(state.Items))}
	for _, item := range state.Items {
		spec := item.Repo

		var remotes map[string]string
		if spec.AdditionalRemotes != nil {
			remotes = make(map[string]string, len(spec.AdditionalRemotes))
			for name, url := range spec.AdditionalRemotes {
				remotes[name] = gitcmd.RedactURL(url)
			}
		}

		safe.Items = append(safe.Items, RunStateItem{
			Repo: RepoSpec{
				Name:                 gitcmd.RedactText(spec.Name),
				Description:          gitcmd.RedactText(spec.Description),
				Provider:             spec.Provider,
				CloneURL:             gitcmd.RedactURL(spec.CloneURL),
				AdditionalRemotes:    remotes,
				TargetPath:           spec.TargetPath,
				Branch:               spec.Branch,
				StrictBranchCheckout: spec.StrictBranchCheckout,
				Strategy:             spec.Strategy,
				Enabled:              spec.Enabled,
				AssumePresent:        spec.AssumePresent,
				Auth: AuthConfig{
					Provider:   spec.Auth.Provider,
					SSHKeyPath: spec.Auth.SSHKeyPath,
					SSHPort:    spec.Auth.SSHPort,
				},
			},
			Status:  item.Status,
			Message: gitcmd.RedactText(item.Message),
		})
	}
	return safe
}

// Load reads state from disk. Missing files return an empty state.
func (s *FileStateStore) Load(ctx context.Context) (RunState, error) {
	if s.path == "" {
		return RunState{}, errors.New("state file path is empty")
	}
	if ctx.Err() != nil {
		return RunState{}, ctx.Err()
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	data, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return RunState{}, nil
		}
		return RunState{}, fmt.Errorf("read state file: %w", err)
	}

	var state RunState
	if err := json.Unmarshal(data, &state); err != nil {
		return RunState{}, fmt.Errorf("unmarshal state: %w", err)
	}

	return state, nil
}
