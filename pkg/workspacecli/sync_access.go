// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package workspacecli

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"gopkg.in/yaml.v3"

	"github.com/gizzahub/gzh-cli-gitforge/pkg/config"
	"github.com/gizzahub/gzh-cli-gitforge/pkg/reposync"
)

// workspaceAccessConfigs lists the configs whose declarations bind a sync of
// configPath: the file itself and the config of every config workspace that the
// sync descends into, at any depth. Configs above a repository are found without
// being listed, but these may also name repositories outside their own tree.
//
// A nil cfg means the tree did not load, often because one child is broken. Every
// config is read from its file alone, so the broken one still counts as a config
// whose access is unknown.
func workspaceAccessConfigs(configPath string, cfg *config.Config) []string {
	if cfg == nil {
		cfg = readConfigAlone(configPath)
	}
	paths := []string{configPath}
	seen := repoPaths{accessPathKey(filepath.Dir(configPath), ""): true}
	for i := 0; i < len(paths); i++ {
		if i > 0 {
			cfg = readConfigAlone(paths[i])
		}
		for name, ws := range config.GetConfigWorkspaces(cfg) {
			dir := resolveWorkspacePath(config.WorkspacePathOrName(ws.Path, name), filepath.Dir(paths[i]))
			key := accessPathKey(dir, "")
			if seen[key] {
				continue
			}
			child := config.ChildConfigPath(dir)
			if _, err := os.Stat(child); !os.IsNotExist(err) {
				seen[key] = true
				paths = append(paths, child)
			}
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
// most one per repository, no deletion that dropForbiddenDeletes rejects, and
// read-only wherever push would refuse to write. A planner sees only its own
// workspace, so a read-only entry that plans nothing itself is known only here.
//
// unknown holds the repositories whose access no config could tell. They keep
// local work, and their push access must be neither granted nor lifted. The
// warnings name every action that was dropped or weakened.
func settleActions(actions []reposync.Action, baseDir string, accessConfigs []string) (settled []reposync.Action, unknown repoPaths, warnings []string) {
	warn := func(format string, args ...any) {
		if message := fmt.Sprintf(format, args...); !slices.Contains(warnings, message) {
			warnings = append(warnings, message)
		}
	}

	unknown = make(repoPaths)
	settled = make([]reposync.Action, 0, len(actions))
	for _, action := range deduplicateActions(dropForbiddenDeletes(actions, baseDir, accessConfigs, warn), baseDir) {
		target := action.Repo.TargetPath
		if target == "" || action.ReadOnly || action.Type == reposync.ActionDelete {
			settled = append(settled, action)
			continue
		}

		readOnly, err := config.WorkspaceDeclaredReadOnly(absoluteFrom(target, baseDir), accessConfigs...)
		switch {
		case readOnly:
			action.ReadOnly = true
			action.Strategy = reposync.StrategyPull
		case err != nil:
			unknown[accessPathKey(target, baseDir)] = true
			warn("Not pushing, and keeping the recorded access, where access cannot be determined: %v", err)
			// Every other strategy can discard local work.
			if !slices.Contains([]reposync.Strategy{
				reposync.StrategyPull, reposync.StrategyFetch, reposync.StrategyRebase, reposync.StrategySkip,
			}, action.Strategy) {
				warn("Using 'pull' instead of '%s' where access cannot be determined: %v", action.Strategy, err)
				action.Strategy = reposync.StrategyPull
			}
		}
		settled = append(settled, reposync.SettleSkip(action, absoluteFrom(target, baseDir)))
	}
	return settled, unknown, warnings
}

// dropForbiddenDeletes removes every deletion of a directory that something
// still claims: a repository another action syncs there or below, or a config,
// as config.WorkspaceRemovalVeto tells. An orphan of one workspace may belong
// to another. It must run before duplicates are merged: workspaces sharing a
// directory plan the same deletion, and one that may not delete it decides.
func dropForbiddenDeletes(actions []reposync.Action, baseDir string, accessConfigs []string, warn func(string, ...any)) []reposync.Action {
	listed := make(repoPaths)
	for _, action := range actions {
		if action.Type != reposync.ActionDelete && action.Repo.TargetPath != "" {
			listed[accessPathKey(action.Repo.TargetPath, baseDir)] = true
		}
	}

	forbidden := make(repoPaths)
	for _, action := range actions {
		if action.Type != reposync.ActionDelete || action.Repo.TargetPath == "" || forbidden.has(action.Repo.TargetPath, baseDir) {
			continue
		}
		target := accessPathKey(action.Repo.TargetPath, baseDir)
		if listed.anyWithin(target, baseDir) {
			warn("Keeping '%s': another entry lists a repository there", target)
			forbidden[target] = true
			continue
		}
		// Only the workspace that planned the deletion marked it read-only.
		reason, err := config.WorkspaceRemovalVeto(absoluteFrom(action.Repo.TargetPath, baseDir), action.ReadOnly, accessConfigs...)
		switch {
		case err != nil:
			warn("Keeping '%s': cannot tell whether a config protects it: %v", target, err)
			forbidden[target] = true
		case reason != "":
			warn("Keeping '%s': %s", target, reason)
			forbidden[target] = true
		}
	}

	return slices.DeleteFunc(slices.Clone(actions), func(action reposync.Action) bool {
		return action.Type == reposync.ActionDelete && action.Repo.TargetPath != "" && forbidden.has(action.Repo.TargetPath, baseDir)
	})
}

// limitToReadOnly applies the read-only access of an enclosing workspace to
// the actions planned below it: nothing there is deleted, and everything else
// only pulls.
func limitToReadOnly(actions []reposync.Action, warn func(string, ...any)) []reposync.Action {
	kept := make([]reposync.Action, 0, len(actions))
	for _, action := range actions {
		if action.Type == reposync.ActionDelete {
			warn("Keeping '%s': it is in a read-only workspace", action.Repo.TargetPath)
			continue
		}
		kept = append(kept, action)
	}
	markActionsReadOnly(kept)
	return kept
}

func absoluteFrom(path, baseDir string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(baseDir, path)
}
