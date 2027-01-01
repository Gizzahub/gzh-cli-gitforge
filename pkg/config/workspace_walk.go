// Copyright (c) 2027 Gizzahub
// SPDX-License-Identifier: MIT

package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
)

// ErrNoChildConfig reports a config workspace whose directory holds no config.
var ErrNoChildConfig = errors.New("no config in workspace")

// ConfigNode is one config that a sync of a root config descends into.
type ConfigNode struct {
	Label     string      // the workspace names from the root, joined by "/"; empty for the root
	Dir       string      // absolute directory of the config
	Path      string      // the config file, which is missing when Err is ErrNoChildConfig
	Chain     ConfigChain // config directories from the root to Dir, both included
	Workspace *Workspace  // the entry that leads here; nil for the root
	Parent    *ConfigNode // the config that holds Workspace; nil for the root
	Config    *Config     // nil when the config did not load
	ReadOnly  bool        // whether any entry from the root to here is read-only
	Err       error       // why Config or its workspaces are missing or incomplete
}

// Depth is the number of config workspaces between the root and n.
func (n *ConfigNode) Depth() int {
	return len(n.Chain) - 1
}

// Enclosing lists the config directories above n, the root's first.
func (n *ConfigNode) Enclosing() []string {
	return n.Chain[:len(n.Chain)-1]
}

// WalkConfigs lists root, the config in rootDir, and every config below it that
// sync descends into by SyncsConfigWorkspace. A config comes before the deeper
// ones, and configs of the same depth follow the order of their workspace names,
// so the nearest declaration of a repository is always the first.
//
// A child config that is missing or does not load is listed with its Err and
// does not hide its siblings. Only a cycle or too deep a nesting refuses the
// whole walk.
// The walk writes nothing, so a caller can refuse a tree before any change.
func WalkConfigs(rootDir string, root *Config) ([]*ConfigNode, error) {
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve config path %s: %w", rootDir, err)
	}
	rootPath := ChildConfigPath(absRoot)
	if root != nil && root.ConfigPath != "" {
		rootPath = root.ConfigPath
	}
	nodes := []*ConfigNode{{Dir: absRoot, Path: rootPath, Chain: ConfigChain{absRoot}, Config: root}}
	for i := 0; i < len(nodes); i++ {
		children, err := childConfigNodes(nodes[i])
		if err != nil {
			return nil, err
		}
		nodes = append(nodes, children...)
	}
	return nodes, nil
}

func childConfigNodes(parent *ConfigNode) ([]*ConfigNode, error) {
	workspaces := GetConfigWorkspaces(parent.Config)
	names := make([]string, 0, len(workspaces))
	for name := range workspaces {
		names = append(names, name)
	}
	slices.Sort(names)

	var nodes []*ConfigNode
	for _, name := range names {
		ws := workspaces[name]
		dir, err := ResolvePath(parent.Dir, WorkspacePathOrName(ws.Path, name))
		if err != nil {
			return nil, fmt.Errorf("failed to resolve workspace '%s' path '%s' in %s: %w", name, ws.Path, parent.Path, err)
		}
		// An entry without a type that names its own config directory was never
		// a nested config. Sync skips it with a warning.
		if ws.Type == "" && (dir == parent.Dir || SameDir(dir, parent.Dir)) {
			continue
		}
		chain, err := parent.Chain.Enter(dir)
		if err != nil {
			return nil, fmt.Errorf("failed to load workspace '%s' in %s: %w", name, parent.Path, err)
		}
		node := &ConfigNode{
			Label:     name,
			Dir:       dir,
			Path:      ChildConfigPath(dir),
			Chain:     chain,
			Workspace: ws,
			Parent:    parent,
			ReadOnly:  parent.ReadOnly || ws.Access.IsReadOnly(),
		}
		if parent.Label != "" {
			node.Label = parent.Label + "/" + name
		}
		node.load()
		if errors.Is(node.Err, ErrConfigCycle) || errors.Is(node.Err, ErrConfigDepth) {
			return nil, node.Err
		}
		nodes = append(nodes, node)
	}
	return nodes, nil
}

func (n *ConfigNode) load() {
	// Asked of the file itself: a config whose parent: is missing fails with
	// ErrNotExist too, but that one is broken, not absent.
	if _, err := os.Stat(n.Path); errors.Is(err, os.ErrNotExist) {
		n.Err = fmt.Errorf("%w: %s", ErrNoChildConfig, n.Path)
		return
	}
	cfg, err := LoadConfigLevel(n.Dir, filepath.Base(n.Path))
	if err != nil {
		n.Err = err
		return
	}
	n.Config = cfg
	n.Err = LoadWorkspaces(n.Dir, cfg, HybridMode)
}

// ChildConfigPath returns the config file of a config workspace in dir, which
// sync and status look for in the same order. Without one it names the file
// that sync would create.
func ChildConfigPath(dir string) string {
	preferred := filepath.Join(dir, ".gz-git.yaml")
	if _, err := os.Lstat(preferred); errors.Is(err, os.ErrNotExist) {
		if alternative := filepath.Join(dir, ".gz-git.yml"); hasFile(dir, ".gz-git.yml") {
			return alternative
		}
	}
	return preferred
}

// LoadConfigLevel loads one config with its parent: chain, but without the
// configs of its config workspaces. Like LoadConfigRecursive it makes the
// workspace paths absolute and refuses an entry that no kind fits. Unlike it,
// a broken config further down does not fail this one.
func LoadConfigLevel(path, configFile string) (*Config, error) {
	cfg, err := loadConfigRecursiveWithVisited(path, configFile, make(map[string]bool), nil, false, 0)
	if err != nil {
		return nil, err
	}
	for name, ws := range cfg.Workspaces {
		if ws == nil {
			delete(cfg.Workspaces, name) // an empty entry declares nothing
			continue
		}
		if _, err := ws.Kind(); err != nil {
			return nil, fmt.Errorf("workspace '%s' in %s: %w", name, cfg.ConfigPath, err)
		}
		resolved, err := ResolvePath(path, WorkspacePathOrName(ws.Path, name))
		if err != nil {
			return nil, fmt.Errorf("failed to resolve workspace '%s' path '%s' in %s: %w", name, ws.Path, cfg.ConfigPath, err)
		}
		ws.Path = resolved
	}
	return cfg, nil
}
