// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package workspacecli

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/gizzahub/gzh-cli-gitforge/pkg/config"
	"github.com/gizzahub/gzh-cli-gitforge/pkg/reposync"
)

// workspaceAccessConfigs lists the configs whose access declarations bind a
// sync of configPath: the file itself and the child config of every config
// workspace. Configs above a repository are found without being listed, but
// these may also name repositories outside their own tree.
//
// A nil cfg means the tree did not load, often because one child is broken. The
// children are then read from the file alone, so the broken one still counts as
// a config whose access is unknown.
func workspaceAccessConfigs(configPath string, cfg *config.Config) []string {
	if cfg == nil {
		cfg = readConfigAlone(configPath)
	}
	if cfg != nil && cfg.Parent == "" && len(cfg.Workspaces) == 0 {
		return nil // nothing in it can declare access
	}
	paths := []string{configPath}
	configDir := filepath.Dir(configPath)
	for name, ws := range config.GetConfigWorkspaces(cfg) {
		path := ws.Path
		if path == "" {
			path = name
		}
		child := filepath.Join(resolveWorkspacePath(path, configDir), DefaultConfigFile)
		if _, err := os.Stat(child); err == nil {
			paths = append(paths, child)
		}
	}
	slices.Sort(paths[1:])
	return paths
}

// readConfigAlone parses one config without its parent or children, or returns
// nil when even that fails.
func readConfigAlone(path string) *config.Config {
	data, err := config.ReadConfigFile(path)
	if err != nil {
		return nil
	}
	var cfg config.Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil
	}
	if err := config.NewValidator().ExpandEnvVarsInConfig(&cfg); err != nil {
		return nil
	}
	return &cfg
}

// settleActions turns the actions of all planners into the ones to run: at
// most one per repository, none that deletes a repository another entry lists,
// and read-only wherever push would refuse to write. A planner sees only its
// own workspace, so a read-only entry that plans nothing itself is known only
// here. The returned warnings name every action it dropped or weakened.
func settleActions(actions []reposync.Action, baseDir string, accessConfigs []string) (settled []reposync.Action, warnings []string) {
	warn := func(format string, args ...any) {
		if message := fmt.Sprintf(format, args...); !slices.Contains(warnings, message) {
			warnings = append(warnings, message)
		}
	}

	settled = make([]reposync.Action, 0, len(actions))
	for _, action := range deduplicateActions(dropDeletesOfListed(actions, baseDir, warn), baseDir) {
		target := action.Repo.TargetPath
		if target == "" || action.ReadOnly {
			settled = append(settled, action)
			continue
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(baseDir, target)
		}

		readOnly, err := config.WorkspaceDeclaredReadOnly(target, accessConfigs...)
		// Every other strategy, an empty one included, discards local work.
		keepsWork := slices.Contains([]reposync.Strategy{
			reposync.StrategyPull, reposync.StrategyFetch, reposync.StrategyRebase,
		}, action.Strategy)
		switch {
		case action.Type == reposync.ActionDelete && readOnly:
			warn("Keeping '%s': a config declares it read-only", target)
			continue
		case action.Type == reposync.ActionDelete && err != nil:
			warn("Keeping '%s': cannot tell whether it is read-only: %v", target, err)
			continue
		case readOnly:
			action.ReadOnly = true
			action.Strategy = reposync.StrategyPull
		case err != nil && !keepsWork:
			warn("Using 'pull' instead of '%s' where access cannot be determined: %v", action.Strategy, err)
			action.Strategy = reposync.StrategyPull
		}
		settled = append(settled, action)
	}
	return settled, warnings
}

// dropDeletesOfListed removes the deletion of a directory that is, or holds, a
// repository another action syncs: an orphan of one workspace may belong to
// another.
func dropDeletesOfListed(actions []reposync.Action, baseDir string, warn func(string, ...any)) []reposync.Action {
	var listed []string
	for _, action := range actions {
		if action.Type != reposync.ActionDelete && action.Repo.TargetPath != "" {
			listed = append(listed, accessPathKey(action.Repo.TargetPath, baseDir))
		}
	}

	kept := make([]reposync.Action, 0, len(actions))
	for _, action := range actions {
		if action.Type == reposync.ActionDelete && action.Repo.TargetPath != "" {
			target := accessPathKey(action.Repo.TargetPath, baseDir)
			if slices.ContainsFunc(listed, func(path string) bool {
				return path == target || strings.HasPrefix(path, target+string(filepath.Separator))
			}) {
				warn("Keeping '%s': another entry lists a repository there", target)
				continue
			}
		}
		kept = append(kept, action)
	}
	return kept
}
