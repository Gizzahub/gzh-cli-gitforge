// Copyright (c) 2027 Gizzahub
// SPDX-License-Identifier: MIT

package workspacecli

import (
	"errors"
	"fmt"
	"slices"

	"github.com/gizzahub/gzh-cli-gitforge/pkg/config"
	"github.com/gizzahub/gzh-cli-gitforge/pkg/reposync"
)

// dropDirs returns dirs sorted, each once, without those in known.
func dropDirs(dirs []string, known repoPaths) []string {
	seen := make(repoPaths)
	var kept []string
	for _, dir := range dirs {
		if key := accessPathKey(dir, ""); !known[key] && !seen[key] {
			seen[key] = true
			kept = append(kept, dir)
		}
	}
	slices.Sort(kept)
	return kept
}

// dropTargets is dropDirs for the repositories that actions sync, whose configs
// a recursive sync goes on to read. It does not read a skipped repository.
func dropTargets(dirs []string, actions []reposync.Action, baseDir string) []string {
	targets := make(repoPaths)
	for _, action := range actions {
		if action.Type != reposync.ActionDelete && action.Type != reposync.ActionSkip && action.Repo.TargetPath != "" {
			targets[accessPathKey(action.Repo.TargetPath, baseDir)] = true
		}
	}
	return dropDirs(dirs, targets)
}

// errMissingConfigs fails a sync whose config workspaces in dirs hold no config:
// without it, the run looks complete while their repositories were never
// considered.
func errMissingConfigs(dirs []string) error {
	errs := make([]error, 0, len(dirs))
	for _, dir := range dirs {
		errs = append(errs, fmt.Errorf("config workspace %q has no config; create %s there and sync again", dir, DefaultConfigFile))
	}
	return errors.Join(errs...)
}

// loadSyncConfig loads the config that a sync starts from, with absolute
// workspace paths but without its config workspaces, which config.WalkConfigs
// loads one by one. It writes nothing, so a tree that no sync can plan (see
// config.IsConfigTreeError) is refused before any change.
//
// An error next to a config tells what does not load further down. The rest can
// still be synced.
func loadSyncConfig(configDir, configFile string) (*config.Config, error) {
	// status loads the tree with this call and refuses the same ones.
	_, treeErr := config.LoadConfigRecursive(configDir, configFile)
	if config.IsConfigTreeError(treeErr) {
		return nil, treeErr
	}

	// The walk also follows entries without a type. It gets a config of its own,
	// because the caller must still tell declared workspaces from found ones.
	probe, err := config.LoadConfigLevel(configDir, configFile)
	if err != nil {
		return nil, err
	}
	if config.LoadWorkspaces(configDir, probe, config.HybridMode) == nil {
		if _, err := config.WalkConfigs(configDir, probe); err != nil {
			return nil, err
		}
	}

	cfg, err := config.LoadConfigLevel(configDir, configFile)
	if err != nil {
		return nil, err
	}
	return cfg, treeErr
}
