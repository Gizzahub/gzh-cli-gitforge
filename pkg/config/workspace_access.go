// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package config

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/gizzahub/gzh-cli-gitforge/pkg/repository"
)

// WorkspacePushAccess resolves the nearest configured workspace declaration
// for repoPath. It walks through every ancestor config rather than stopping at
// a repository's own config: a parent workspace owns the access decision for a
// third-party child checkout.
func WorkspacePushAccess(repoPath string) (WorkspaceAccess, string, error) {
	return WorkspacePushAccessContext(context.Background(), repoPath)
}

// WorkspacePushAccessContext is WorkspacePushAccess with caller cancellation
// for the repository-local Git metadata query.
func WorkspacePushAccessContext(ctx context.Context, repoPath string) (WorkspaceAccess, string, error) {
	if access, found, err := workspaceAccessMarker(ctx, repoPath); err != nil || found {
		return access, filepath.Join(repoPath, ".git", "config"), err
	}

	var resolvedAccess WorkspaceAccess
	var resolvedSource string
	err := visitWorkspaceAccess(repoPath, func(access WorkspaceAccess, found bool, source string, loadErr error) (bool, error) {
		if loadErr != nil {
			resolvedAccess, resolvedSource = "", source
			return true, loadErr
		}
		if found {
			// A read-only declaration is a hard boundary. Continue past a
			// read-write match so an outer owner can still forbid writes.
			resolvedAccess, resolvedSource = access, source
		}
		return found && access.IsReadOnly(), nil
	})
	return resolvedAccess, resolvedSource, err
}

// WorkspaceDeclaredReadOnly reports whether a config declares repoPath
// read-only: one above the repository, by the rule WorkspacePushAccess uses,
// or one of configPaths, which need not be above it. The record a sync left in
// the repository is not read, so removing the declaration lifts the contract.
// A config that cannot be read is an error unless another one answers.
func WorkspaceDeclaredReadOnly(repoPath string, configPaths ...string) (bool, error) {
	repoAbs, err := canonicalWorkspacePath(repoPath)
	if err != nil {
		return false, err
	}
	var errs []error
	readOnly := false
	note := func(access WorkspaceAccess, found bool, loadErr error) {
		if loadErr != nil {
			errs = append(errs, loadErr)
			return
		}
		readOnly = readOnly || (found && access.IsReadOnly())
	}
	if err := visitWorkspaceAccess(repoPath, func(access WorkspaceAccess, found bool, _ string, loadErr error) (bool, error) {
		note(access, found, loadErr)
		return readOnly, nil
	}); err != nil {
		errs = append(errs, err)
	}
	for _, configPath := range configPaths {
		if readOnly {
			break
		}
		note(workspaceAccessInFile(configPath, repoAbs))
	}
	if readOnly {
		return true, nil
	}
	return false, errors.Join(errs...)
}

// visitWorkspaceAccess calls visit with the answer of every config above
// repoPath, the nearest first, until visit stops the walk or fails.
func visitWorkspaceAccess(repoPath string, visit func(access WorkspaceAccess, found bool, source string, err error) (stop bool, _ error)) error {
	repoAbs, err := canonicalWorkspacePath(repoPath)
	if err != nil {
		return err
	}
	configPaths, walkErr := ancestorAccessConfigs(repoPath)
	for _, configPath := range configPaths {
		source, err := canonicalWorkspacePath(configPath)
		if err != nil {
			return err
		}
		access, found, loadErr := workspaceAccessInFile(configPath, repoAbs)
		if stop, err := visit(access, found, source, loadErr); stop || err != nil {
			return err
		}
	}
	return walkErr
}

// ancestorAccessConfigs lists the configs at or above repoPath, the nearest
// first. With an error it still returns the ones found before it.
func ancestorAccessConfigs(repoPath string) ([]string, error) {
	// Preserve the lexical path for config discovery. A workspace may expose an
	// external checkout through a symlink whose owning config is not an ancestor
	// of the resolved physical path.
	start, err := filepath.Abs(repoPath)
	if err != nil {
		return nil, fmt.Errorf("resolve workspace path %s: %w", repoPath, err)
	}
	var configPaths []string
	for {
		configDir, configPath, err := findConfigUpward(start, projectConfigNames())
		if err != nil || configPath == "" {
			return configPaths, err
		}
		configPaths = append(configPaths, configPath)
		parent := filepath.Dir(configDir)
		if parent == configDir {
			return configPaths, nil
		}
		start = parent
	}
}

func workspaceAccessInFile(configPath, repoAbs string) (WorkspaceAccess, bool, error) {
	return workspaceAccessInFileVisited(configPath, repoAbs, map[string]bool{})
}

func workspaceAccessInFileVisited(configPath, repoAbs string, visited map[string]bool) (WorkspaceAccess, bool, error) {
	canonicalConfig, err := enterAccessConfig(configPath, visited)
	if err != nil {
		return "", false, err
	}
	defer delete(visited, canonicalConfig)

	cfg, bases, err := readAccessConfig(configPath, canonicalConfig)
	if err != nil {
		return "", false, err
	}
	var resolved WorkspaceAccess
	var resolvedFound bool
	for _, base := range bases {
		access, found, err := findWorkspaceAccess(base, cfg.Workspaces, repoAbs)
		if err != nil || (found && access.IsReadOnly()) {
			return access, found, err
		}
		if found {
			resolved, resolvedFound = access, true
		}
	}
	if cfg.Parent != "" {
		parents, err := workspaceAccessParents(bases, cfg.Parent)
		if err != nil {
			return "", false, err
		}
		for _, parent := range parents {
			access, found, err := workspaceAccessInFileVisited(parent, repoAbs, visited)
			if err != nil || (found && access.IsReadOnly()) {
				return access, found, err
			}
			if found {
				resolved, resolvedFound = access, true
			}
		}
	}
	return resolved, resolvedFound, nil
}

// enterAccessConfig marks a config as being read, and fails when it already is:
// its `parent:` chain then leads back to it. The caller removes the mark.
func enterAccessConfig(configPath string, visited map[string]bool) (canonicalConfig string, err error) {
	canonicalConfig, err = canonicalWorkspacePath(configPath)
	if err != nil {
		return "", err
	}
	if visited[canonicalConfig] {
		return "", fmt.Errorf("workspace access config parent cycle at %s", canonicalConfig)
	}
	visited[canonicalConfig] = true
	return canonicalConfig, nil
}

// readAccessConfig parses one config without its parent and returns the
// directories its relative paths may start from.
func readAccessConfig(configPath, canonicalConfig string) (cfg Config, bases []string, err error) {
	// #nosec G304 -- a discovered project config, one the caller syncs from, or a parent either names.
	data, err := ReadConfigFile(canonicalConfig)
	if err != nil {
		return Config{}, nil, fmt.Errorf("read workspace access config %s: %w", configPath, err)
	}
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return Config{}, nil, fmt.Errorf("parse workspace access config %s: %w", configPath, err)
	}
	bases, err = workspaceAccessBases(configPath, canonicalConfig)
	return cfg, bases, err
}

// WorkspaceRemovalVeto tells why dirPath, a directory no longer wanted by the
// workspace at its parent directory, must not be removed, or returns "" when
// it may be. Two kinds of declaration forbid it, in a config above dirPath or
// one of configPaths: a read-only workspace that holds dirPath, and any
// workspace or listed repository at or below dirPath, whether or not a sync
// acts on it. The list that a sync generated for the owner does not count. A
// repository list taken from `parent:` counts from the directory of the config
// that inherits it, whoever wrote either file, and from that of the parent.
//
// The configs of config workspaces count too, at any depth, and also those
// that sync.recursive does not turn on. A config inside a forge or git
// workspace counts only when it lies above dirPath or is one of configPaths.
//
// ownerReadOnly says that the workspace asking is itself read-only. Its own
// declaration does not stop it from cleaning up. A config that cannot be read,
// or that links lead back to without end, is an error, and the directory must
// then stay as well.
func WorkspaceRemovalVeto(dirPath string, ownerReadOnly bool, configPaths ...string) (reason string, err error) {
	dirAbs, err := canonicalWorkspacePath(dirPath)
	if err != nil {
		return "", err
	}
	owner := filepath.Dir(dirAbs)

	above, aboveErr := ancestorAccessConfigs(dirPath)
	errs := []error{aboveErr}
	var queue []accessConfigStep
	for _, configPath := range slices.Concat(above, configPaths) {
		queue = append(queue, accessConfigStep{configPath: configPath})
	}
	var trail []string // of the config being read, itself included

	visit := func(configPath, written string, ws *Workspace, inherited bool) error {
		declared, err := canonicalWorkspacePath(written)
		if err != nil {
			return err
		}
		access := WorkspaceAccess("")
		if ws != nil {
			access = ws.Access
			child, err := childAccessConfig(written, ws)
			if err != nil {
				errs = append(errs, err)
			} else if child != "" {
				queue = append(queue, accessConfigStep{child, trail})
			}
		}
		if pathContains(declared, dirAbs) {
			if !access.IsValid() {
				return fmt.Errorf("workspace at %s has invalid access %q", declared, access)
			}
			if access.IsReadOnly() && (declared != owner || !ownerReadOnly) {
				reason = "a config declares it read-only"
			}
		}
		if reason == "" && pathContains(dirAbs, declared) && (inherited || !generatedListOf(configPath, owner)) {
			reason = "a config declares a workspace there"
		}
		return nil
	}

	// An error does not end the search: a later config may still give the reason.
	seen := accessConfigsRead{}
	for i := 0; i < len(queue); i++ {
		next, err := seen.enter(queue[i])
		errs = append(errs, err)
		if next == nil {
			continue
		}
		trail = next
		// Each config starts its own parent chain. A child whose `parent:`
		// names the config that led here is no cycle.
		errs = append(errs, visitDeclaredWorkspaces(queue[i].configPath, visit))
		if reason != "" {
			return reason, nil
		}
	}
	return "", errors.Join(errs...)
}

// accessConfigStep is a config to read. Its trail holds the directories of the
// configs that led to it.
type accessConfigStep struct {
	configPath string
	trail      []string
}

// accessConfigsRead holds the configs already read, each with the directory it
// was read from, both as written and with its links resolved.
type accessConfigsRead map[struct{ file, dir string }]bool

// enter returns the trail of a config to read, itself included, or nil when it
// was read before. A config counts once for each path that leads to its
// directory, because its relative paths may start there. Links can spell such
// paths without end. So a directory read before is refused under another path
// where sync refuses it too: in a cycle and below MaxConfigDepth.
func (r accessConfigsRead) enter(step accessConfigStep) ([]string, error) {
	type place = struct{ file, dir string }
	file, fileErr := canonicalWorkspacePath(step.configPath)
	dir, dirErr := canonicalWorkspacePath(filepath.Dir(step.configPath))
	written, writtenErr := filepath.Abs(filepath.Dir(step.configPath))
	if err := errors.Join(fileErr, dirErr, writtenErr); err != nil {
		return nil, err
	}
	if r[place{file, written}] {
		return nil, nil
	}
	if r[place{file, dir}] {
		if slices.Contains(step.trail, dir) {
			return nil, fmt.Errorf("%w: %s", ErrConfigCycle, written)
		}
		if len(step.trail) > MaxConfigDepth {
			return nil, fmt.Errorf("%w (max %d): %s", ErrConfigDepth, MaxConfigDepth, written)
		}
	}
	r[place{file, written}] = true
	r[place{file, dir}] = true
	return append(slices.Clone(step.trail), dir), nil
}

// childAccessConfig returns the config in dir, the directory of ws, when ws is
// a config workspace. It returns "" for any other workspace and when dir holds
// no config. A link that leads nowhere is returned, so that reading it fails.
func childAccessConfig(dir string, ws *Workspace) (string, error) {
	// An entry whose type conflicts with its source fits no kind. Its config
	// may still declare something, so it is read as well.
	if kind, err := ws.Kind(); err == nil && kind != WorkspaceTypeConfig {
		return "", nil
	}
	path := ChildConfigPath(dir)
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return "", nil
	} else if err != nil {
		return "", fmt.Errorf("find the config of workspace %s: %w", dir, err)
	}
	return path, nil
}

// generatedListOf reports whether configPath is the repository list a sync
// wrote into owner. It repeats what an earlier run found there, orphans
// included, so it declares nothing.
func generatedListOf(configPath, owner string) bool {
	dir, err := canonicalWorkspacePath(filepath.Dir(configPath))
	if err != nil || dir != owner {
		return false
	}
	format, err := DetectChildConfigFormat(configPath)
	return err == nil && format == ChildConfigFormatAutoGenerated
}

// repositoryList is the "repositories" list of a config, disabled entries
// included.
type repositoryList struct {
	// paths holds the path of each entry, or the name that stands in for it.
	// `workspace sync` clones there, whatever the format of the list.
	paths []string
	// names holds the names of the entries of a gzh.yaml list, where
	// `workspace status` used to look for them. A repository may still be there,
	// so orphan cleanup keeps it. They apply next to the config only: a config
	// that takes the list from `parent:` uses paths.
	names []string
	kind  ConfigKind // of the config
}

// declaredRepositories reads the repository list of a config. For a gzh.yaml
// list both paths and names count; see repositoryList.names.
func declaredRepositories(canonicalConfig string) (repositoryList, error) {
	// #nosec G304 -- the config readAccessConfig has just read.
	data, err := ReadConfigFile(canonicalConfig)
	if err != nil {
		return repositoryList{}, fmt.Errorf("read repository list %s: %w", canonicalConfig, err)
	}
	var list struct {
		Repositories []struct {
			Name string `yaml:"name"`
			URL  string `yaml:"url"`
			Path string `yaml:"path"`
		} `yaml:"repositories"`
	}
	if err := yaml.Unmarshal(data, &list); err != nil {
		return repositoryList{}, fmt.Errorf("parse repository list %s: %w", canonicalConfig, err)
	}
	declared := repositoryList{kind: DetectConfigKind(data)}
	isGzh := declared.kind == KindRepositories && IsGzhYaml(data)
	for _, repo := range list.Repositories {
		path := cmp.Or(repo.Path, repo.Name)
		if path == "" {
			if path, err = repository.ExtractRepoNameFromURL(repo.URL); err != nil {
				return repositoryList{}, fmt.Errorf("repository list %s: %w", canonicalConfig, err)
			}
		}
		declared.paths = append(declared.paths, path)
		if isGzh && repo.Name != "" {
			// The name was joined as it is, a leading "/" or "~/" included.
			declared.names = append(declared.names, "./"+repo.Name)
		}
	}
	return declared, nil
}

// visitDeclaredWorkspaces calls visit for every workspace and every listed
// repository a config declares, nested ones and those of its parents included.
// For a listed repository ws is nil, and inherited says that the path is the one
// it has for a config that takes the list from `parent:`. The path is passed as
// written, with its links unresolved: paths in the config of a linked directory
// start at the link.
func visitDeclaredWorkspaces(configPath string, visit declarationVisitor) error {
	chain := declarationChain{visited: map[string]bool{}, visit: visit}
	return chain.follow(configPath, nil)
}

type declarationVisitor func(configPath, written string, ws *Workspace, inherited bool) error

// declarationChain visits what a config and its parents declare.
type declarationChain struct {
	visited map[string]bool
	visit   declarationVisitor
}

// follow visits the declarations of one config, then those of its parents.
// heirBases are the directories of the configs below it that still lack a
// repository list: the paths in the list they inherit start there.
func (c declarationChain) follow(configPath string, heirBases []string) error {
	canonicalConfig, err := enterAccessConfig(configPath, c.visited)
	if err != nil {
		return err
	}
	defer delete(c.visited, canonicalConfig)

	cfg, bases, err := readAccessConfig(configPath, canonicalConfig)
	if err != nil {
		return err
	}
	repositories, err := declaredRepositories(canonicalConfig)
	if err != nil {
		return err
	}
	visitHere := func(written string, ws *Workspace) error {
		return c.visit(configPath, written, ws, false)
	}
	visitInherited := func(written string, ws *Workspace) error {
		return c.visit(configPath, written, ws, true)
	}
	for _, base := range bases {
		if err := visitWorkspaceMap(base, cfg.Workspaces, visitHere); err != nil {
			return err
		}
		if err := visitRepositoryList(base, slices.Concat(repositories.paths, repositories.names), visitHere); err != nil {
			return err
		}
	}
	for _, base := range heirBases {
		if err := visitRepositoryList(base, repositories.paths, visitInherited); err != nil {
			return err
		}
	}
	switch {
	case len(repositories.paths) > 0:
		heirBases = nil // The nearest list replaces those of the parents.
	case repositories.kind == KindRepositories:
		// A workspace config inherits no list. Any other does, also one that is
		// only a parent here: it can be used on its own.
		heirBases = slices.Concat(heirBases, bases)
	}
	if cfg.Parent == "" {
		return nil
	}
	parents, err := workspaceAccessParents(bases, cfg.Parent)
	if err != nil {
		return err
	}
	for _, parent := range parents {
		if err := c.follow(parent, heirBases); err != nil {
			return err
		}
	}
	return nil
}

func visitWorkspaceMap(base string, workspaces map[string]*Workspace, visit func(written string, ws *Workspace) error) error {
	for name, ws := range workspaces {
		if ws == nil {
			continue
		}
		written := resolveWorkspaceAccessPath(base, WorkspacePathOrName(ws.Path, name))
		if err := visit(written, ws); err != nil {
			return err
		}
		if len(ws.Workspaces) == 0 {
			continue
		}
		// Nested paths may start at a link or at its target.
		declared, err := canonicalWorkspacePath(written)
		if err != nil {
			return err
		}
		for _, nested := range slices.Compact([]string{written, declared}) {
			if err := visitWorkspaceMap(nested, ws.Workspaces, visit); err != nil {
				return err
			}
		}
	}
	return nil
}

func visitRepositoryList(base string, repositories []string, visit func(written string, ws *Workspace) error) error {
	for _, path := range repositories {
		if err := visit(resolveWorkspaceAccessPath(base, path), nil); err != nil {
			return err
		}
	}
	return nil
}

// workspaceAccessBases returns the directories a config's relative paths may
// start from. A linked config is read from its target, but `workspace sync`
// resolves the same paths next to the link, so both readings count. So does the
// directory as written: when it is a link itself, sync takes ".." from there.
func workspaceAccessBases(configPath, canonicalConfig string) ([]string, error) {
	abs, err := filepath.Abs(configPath)
	if err != nil {
		return nil, fmt.Errorf("resolve workspace access config %s: %w", configPath, err)
	}
	linkDir, err := canonicalWorkspacePath(filepath.Dir(abs))
	if err != nil {
		return nil, err
	}
	bases := []string{filepath.Dir(canonicalConfig)}
	for _, dir := range []string{linkDir, filepath.Dir(abs)} {
		if !slices.Contains(bases, dir) {
			bases = append(bases, dir)
		}
	}
	return bases, nil
}

// workspaceAccessParents resolves `parent:` from every base. With two bases
// only one may hold the file; when none does the first is returned, so that
// reading it reports the missing parent.
func workspaceAccessParents(bases []string, parent string) ([]string, error) {
	var all, existing []string
	for _, base := range bases {
		dir, file, err := ResolveParentConfigFile(base, parent)
		if err != nil {
			return nil, err
		}
		path := filepath.Join(dir, file)
		if slices.Contains(all, path) {
			continue
		}
		all = append(all, path)
		if _, err := os.Stat(path); err == nil {
			existing = append(existing, path)
		}
	}
	if len(existing) == 0 {
		return all[:1], nil
	}
	return existing, nil
}

// declaredWorkspacePath resolves the directory of one workspace entry, whose
// path defaults to its name.
func declaredWorkspacePath(base, name string, ws *Workspace) (string, error) {
	rel := ws.Path
	if rel == "" {
		rel = name
	}
	return canonicalWorkspacePath(resolveWorkspaceAccessPath(base, rel))
}

func findWorkspaceAccess(base string, workspaces map[string]*Workspace, repoAbs string) (WorkspaceAccess, bool, error) {
	var resolved WorkspaceAccess
	var foundMatch bool
	for name, ws := range workspaces {
		if ws == nil {
			continue
		}

		declared, err := declaredWorkspacePath(base, name, ws)
		if err != nil {
			return "", false, err
		}
		if pathContains(declared, repoAbs) {
			if !ws.Access.IsValid() {
				return "", false, fmt.Errorf("workspace %q has invalid access %q", name, ws.Access)
			}
			if ws.Access.IsReadOnly() {
				return ws.Access, true, nil
			}
			if access, found, err := findWorkspaceAccess(declared, ws.Workspaces, repoAbs); err != nil || found {
				if err != nil || access.IsReadOnly() {
					return access, found, err
				}
				resolved, foundMatch = access, found
			}
			if ws.Access != "" {
				resolved, foundMatch = ws.Access, true
			}
		}
	}
	return resolved, foundMatch, nil
}

// RecordWorkspaceReadOnly stores the resolved policy in repository-local Git
// metadata. This preserves an external absolute workspace's contract when a
// later push is invoked from outside the owning config tree.
func RecordWorkspaceReadOnly(ctx context.Context, repoPath string) error {
	cmd := exec.CommandContext(ctx, "git", "-C", repoPath, "config", "--local", "gz-git.workspaceAccess", string(WorkspaceAccessReadOnly)) // #nosec G204 -- fixed git config write for a selected repository.
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("record read-only workspace access for %s: %s: %w", repoPath, strings.TrimSpace(string(output)), err)
	}
	return nil
}

// ClearWorkspaceAccessMarker removes a previously persisted read-only contract
// after the owning workspace has successfully synced as read-write.
func ClearWorkspaceAccessMarker(ctx context.Context, repoPath string) error {
	cmd := exec.CommandContext(ctx, "git", "-C", repoPath, "config", "--local", "--unset-all", "gz-git.workspaceAccess") // #nosec G204 -- fixed git config update for a selected repository.
	if output, err := cmd.CombinedOutput(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && (exitErr.ExitCode() == 1 || exitErr.ExitCode() == 5) {
			// Git uses 5 when --unset-all found no matching key in some
			// versions/config layouts; the desired postcondition already holds.
			return nil
		}
		return fmt.Errorf("clear workspace access marker for %s: %s: %w", repoPath, strings.TrimSpace(string(output)), err)
	}
	return nil
}

func workspaceAccessMarker(ctx context.Context, repoPath string) (WorkspaceAccess, bool, error) {
	probe := exec.CommandContext(ctx, "git", "-C", repoPath, "rev-parse", "--git-dir") // #nosec G204 -- fixed git query in the selected repository.
	if err := probe.Run(); err != nil {
		return "", false, nil //nolint:nilerr // a non-repository path can still inherit an ancestor workspace config
	}
	cmd := exec.CommandContext(ctx, "git", "-C", repoPath, "config", "--local", "--get", "gz-git.workspaceAccess") // #nosec G204 -- fixed git config query in the selected repository.
	output, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			return "", false, nil
		}
		return "", false, fmt.Errorf("read repository workspace access marker for %s: %w", repoPath, err)
	}
	access := WorkspaceAccess(strings.TrimSpace(string(output)))
	if access == WorkspaceAccessReadWrite {
		// Only a deny marker is authoritative; allow decisions must still be
		// checked against every owning ancestor config.
		return "", false, nil
	}
	if access != WorkspaceAccessReadOnly {
		return "", false, fmt.Errorf("repository %s has invalid gz-git.workspaceAccess %q", repoPath, access)
	}
	return access, true, nil
}

func pathContains(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !filepath.IsAbs(rel) && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func resolveWorkspaceAccessPath(base, path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	if len(path) >= 2 && path[:2] == "~/" {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, path[2:])
		}
	}
	return filepath.Join(base, path)
}

// canonicalWorkspacePath resolves links up to the deepest existing directory,
// so a workspace that is not cloned yet compares equal to its cloned path.
func canonicalWorkspacePath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve workspace path %s: %w", path, err)
	}
	rest := ""
	for dir := abs; ; dir = filepath.Dir(dir) {
		if resolved, evalErr := filepath.EvalSymlinks(dir); evalErr == nil {
			return filepath.Join(resolved, rest), nil
		}
		if dir == filepath.Dir(dir) {
			return abs, nil
		}
		rest = filepath.Join(filepath.Base(dir), rest)
	}
}
