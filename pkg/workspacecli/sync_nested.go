// Copyright (c) 2027 Gizzahub
// SPDX-License-Identifier: MIT

package workspacecli

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/gizzahub/gzh-cli-gitforge/pkg/config"
	"github.com/gizzahub/gzh-cli-gitforge/pkg/reposync"
)

// nestedConfigDirs lists the directories whose configs a sync leaves out: the
// config workspaces of the config workspaces in accessConfigs, as returned by
// workspaceAccessConfigs. Only the latter are planned with the root. They are
// reported and not synced, because a sync may reset repositories in them that
// no earlier run ever touched.
func nestedConfigDirs(accessConfigs []string) []string {
	planned := make(repoPaths)
	for _, path := range accessConfigs {
		planned[accessPathKey(filepath.Dir(path), "")] = true
	}
	var dirs []string
	for _, path := range accessConfigs[1:] {
		// The planner already told of a config that does not load.
		cfg, err := config.LoadConfigRecursive(filepath.Dir(path), filepath.Base(path))
		if err != nil {
			continue
		}
		dirs = append(dirs, configWorkspaceDirs(path, cfg)...)
	}
	return dropDirs(dirs, planned)
}

// configWorkspaceDirs lists the directories of the config workspaces that cfg,
// the config at configPath, descends into.
func configWorkspaceDirs(configPath string, cfg *config.Config) []string {
	children := workspaceAccessConfigs(configPath, cfg)[1:]
	dirs := make([]string, 0, len(children))
	for _, path := range children {
		dirs = append(dirs, filepath.Dir(path))
	}
	return dirs
}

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

// errUnsyncedConfigs fails a sync that left out the configs in dirs: without
// it, the run looks complete while their repositories were never considered. The
// command to run is left out for a path that is not safe to paste.
func errUnsyncedConfigs(dirs []string) error {
	errs := make([]error, 0, len(dirs))
	for _, dir := range dirs {
		err := fmt.Errorf("nested config workspace %q was not synced", dir)
		if path := filepath.Join(dir, DefaultConfigFile); safeToPaste(path) {
			err = fmt.Errorf("%w; run: gz-git workspace sync -c \"%s\"", err, path)
		}
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// safeToPaste reports whether path, in double quotes, is one literal argument in
// every shell: the user's is unknown, and the path may come from a cloned
// config. No quoting holds in all of them (cmd.exe ignores single quotes), so
// only characters that none of them interprets pass. POSIX shells read a double
// backslash as one.
func safeToPaste(path string) bool {
	return !strings.Contains(path, `\\`) && !strings.ContainsFunc(path, func(r rune) bool {
		return !unicode.In(r, unicode.L, unicode.M, unicode.Nd) && !strings.ContainsRune(`/\:._- `, r)
	})
}
