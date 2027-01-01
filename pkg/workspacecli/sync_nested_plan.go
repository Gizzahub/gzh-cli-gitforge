// Copyright (c) 2027 Gizzahub
// SPDX-License-Identifier: MIT

package workspacecli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/gizzahub/gzh-cli-gitforge/pkg/config"
	"github.com/gizzahub/gzh-cli-gitforge/pkg/reposync"
)

// configTreePlan is what a sync of a root config and the config workspaces
// below it, at any depth, is going to do.
type configTreePlan struct {
	// actions holds the root's actions first, then those of the nearest config.
	// A repository may still appear more than once: settleActions keeps the first.
	actions []reposync.Action
	// configs lists the config files whose declarations bind the sync, the
	// root's first. One that does not load is listed too, because what it
	// declares is unknown.
	configs []string
	// missing lists the directories of config workspaces without a config. A
	// recursive sync may still find one there, in a repository it clones first.
	missing []string
	// err tells everything else that could not be planned. The actions planned
	// for the rest are still valid, but none of them deletes anything.
	err error
}

// nodeActions are the actions that one config of the tree plans.
type nodeActions struct {
	node    *config.ConfigNode
	actions []reposync.Action
}

// configTreePlanner plans the config workspaces of one sync.
type configTreePlanner struct {
	out         io.Writer
	strategyStr string // --strategy, or empty
	dryRun      bool
	kept        *[]reposync.KeptDirectory
	// enclosing holds the config directories above the root of the tree, when
	// that root is itself the config of a repository another config syncs.
	enclosing []string
	// loadErr is what loadSyncConfig found wrong below the root. The walk meets
	// most of it again and names it better, so it counts only when it does not.
	loadErr error

	strategy reposync.Strategy // strategyStr parsed; plan sets it
}

// plan plans every config below the root in nodes, as listed by
// config.WalkConfigs, and joins the result with rootActions, the plan of the
// root itself. A config that is missing, does not load or cannot be planned does
// not stop the others. Since such a config may claim any directory, nothing is
// deleted in that run. Only an invalid strategy override returns an error.
func (p configTreePlanner) plan(ctx context.Context, nodes []*config.ConfigNode, rootActions []reposync.Action) (configTreePlan, error) {
	strategy, err := parseStrategyOverride(p.strategyStr)
	if err != nil {
		return configTreePlan{}, err
	}
	p.strategy = strategy
	if len(nodes) > 1 {
		fmt.Fprintf(p.out, "Found %d recursive config workspaces\n", len(nodes)-1)
	}

	var plan configTreePlan
	var failures []error
	planned := make([]nodeActions, 0, len(nodes))
	for _, node := range nodes {
		p.reportOwnDirectory(node)
		if node.Parent == nil {
			plan.configs = append(plan.configs, node.Path)
			planned = append(planned, nodeActions{node, rootActions})
			continue
		}
		if errors.Is(node.Err, config.ErrNoChildConfig) {
			fmt.Fprintf(p.out, "⚠️  Skipping workspace '%s': no config at %s\n", node.Label, node.Path)
			if !p.wouldBootstrap(node) {
				plan.missing = append(plan.missing, node.Dir)
			}
			continue
		}
		plan.configs = append(plan.configs, node.Path)
		actions, err := p.planNode(ctx, node)
		if err != nil {
			fmt.Fprintf(p.out, "  ⚠️  Config warning: %v\n", err)
			failures = append(failures, fmt.Errorf("child workspace '%s': %w", node.Label, err))
		}
		planned = append(planned, nodeActions{node, actions})
	}
	if len(failures) == 0 && p.loadErr != nil {
		failures = append(failures, p.loadErr)
	}

	actions, conflicts := reconcileConfigTree(planned)
	failures = append(failures, conflicts...)
	if len(failures) > 0 || len(plan.missing) > 0 {
		actions = slices.DeleteFunc(actions, func(action reposync.Action) bool {
			if action.Type != reposync.ActionDelete {
				return false
			}
			fmt.Fprintf(p.out, "⚠️  Keeping '%s': nothing is deleted while a config workspace cannot be planned\n", action.Repo.TargetPath)
			return true
		})
	}
	plan.actions = actions
	plan.err = errors.Join(failures...)
	return plan, nil
}

// enclosingOf lists the config directories above node, the outermost first.
func (p configTreePlanner) enclosingOf(node *config.ConfigNode) []string {
	return slices.Concat(p.enclosing, node.Enclosing())
}

// reportOwnDirectory names the entries of node that lead to its own directory,
// which the walk leaves out.
func (p configTreePlanner) reportOwnDirectory(node *config.ConfigNode) {
	workspaces := config.GetConfigWorkspaces(node.Config)
	names := make([]string, 0, len(workspaces))
	for name := range workspaces {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		path := config.WorkspacePathOrName(workspaces[name].Path, name)
		if pointsAtConfigDir(resolveWorkspacePath(path, node.Dir), node.Dir) {
			fmt.Fprintf(p.out, "⚠️  Skipping workspace '%s': path '%s' points to config directory\n", name, path)
		}
	}
}

// wouldBootstrap reports whether a real run creates the missing config of node
// before it plans, which a dry run only announces. Sync writes configs for the
// root's own workspaces only, never for deeper ones.
func (p configTreePlanner) wouldBootstrap(node *config.ConfigNode) bool {
	if !p.dryRun || node.Depth() != 1 {
		return false
	}
	mode := node.Workspace.ChildConfigMode
	if mode == "" {
		mode = node.Parent.Config.ChildConfigMode
	}
	return mode != config.ChildConfigModeNone
}

// planNode plans the repositories, forge workspaces and git workspaces of one
// config. Each is planned even if another fails, and the error tells all.
//
// The strategy that node settles on is stored in its config, where its own
// config workspaces take it from. They come later in the walk.
func (p configTreePlanner) planNode(ctx context.Context, node *config.ConfigNode) ([]reposync.Action, error) {
	fmt.Fprintf(p.out, "Planning config workspace '%s' (%s)...\n", node.Label, node.Path)

	// A read-only entry further up binds this one as if it said so itself.
	entry := *node.Workspace
	if node.ReadOnly {
		entry.Access = config.WorkspaceAccessReadOnly
	}

	var failures []error
	if node.Err != nil {
		failures = append(failures, node.Err)
	}
	actions, err := p.planRepositories(ctx, node, &entry)
	// A config that does not load fails here for the same reason again.
	if err != nil && node.Err == nil {
		failures = append(failures, err)
	}
	if node.Config != nil {
		inheritWorkspaceStrategy(node.Config, &entry, node.Parent.Config)
	}
	if node.Config == nil || node.Err != nil {
		return actions, errors.Join(failures...)
	}

	cfg := p.withoutConfigLinks(node)
	forge, err := planForgeWorkspaces(ctx, cfg, p.enclosingOf(node), p.out, p.strategyStr, false, p.dryRun, p.kept)
	if err != nil {
		failures = append(failures, fmt.Errorf("failed to plan forge workspaces: %w", err))
	}
	forge = keepActionsOffEnclosingConfigDirs(forge, append(p.enclosingOf(node), node.Dir), node.Label, p.out)
	if node.ReadOnly {
		forge = limitToReadOnly(forge, func(format string, args ...any) {
			fmt.Fprintf(p.out, "  ⚠️  "+format+"\n", args...)
		})
	}

	git, err := planGitWorkspaces(ctx, cfg, node.Dir, p.enclosingOf(node), p.out, p.strategyStr, p.dryRun)
	if err != nil {
		failures = append(failures, fmt.Errorf("failed to plan git workspaces: %w", err))
	}
	if node.ReadOnly {
		markActionsReadOnly(git)
	}

	// A workspace of the root's children keeps its bare name. Deeper names are
	// not unique, so they carry the way there.
	nested := slices.Concat(forge, git)
	if node.Depth() > 1 {
		for i := range nested {
			nested[i].Workspace = node.Label + "/" + nested[i].Workspace
		}
	}
	return append(actions, nested...), errors.Join(failures...)
}

// withoutConfigLinks returns the config of node for the forge and git planners,
// which create a configLink while they plan and replace the file in its place.
// Sync links configs for the root's own workspaces only, so the copy has none,
// and a link that is not there yet is reported.
func (p configTreePlanner) withoutConfigLinks(node *config.ConfigNode) *config.Config {
	return dropConfigLinks(node.Config, node.Dir, func(_ config.WorkspaceType, file, link string) bool {
		if linked, err := config.IsConfigSymlink(file); err != nil || !linked {
			fmt.Fprintf(p.out, "  ⚠️  Not linking %s to %s: only the root config links configs\n", file, link)
		}
		return true
	})
}

// keepUserConfigs returns cfg, the config in dir, for the git planner without
// the configLinks that would replace a file. The forge planner refuses those.
func keepUserConfigs(cfg *config.Config, dir string, out io.Writer) *config.Config {
	return dropConfigLinks(cfg, dir, func(kind config.WorkspaceType, file, link string) bool {
		if kind != config.WorkspaceTypeGit {
			return false
		}
		info, err := os.Lstat(file)
		if os.IsNotExist(err) || err == nil && info.Mode()&os.ModeSymlink != 0 {
			return false
		}
		fmt.Fprintf(out, "  ⚠️  Not linking %s to %s: the file there is not a link\n", file, link)
		return true
	})
}

// dropConfigLinks returns a copy of cfg, the config in dir, without the
// configLinks that drop selects by the kind of workspace, the file to link and
// the link. cfg itself stays as it is.
func dropConfigLinks(cfg *config.Config, dir string, drop func(kind config.WorkspaceType, file, link string) bool) *config.Config {
	unlinkedCfg := *cfg
	unlinkedCfg.Workspaces = maps.Clone(cfg.Workspaces)
	for _, name := range slices.Sorted(maps.Keys(cfg.Workspaces)) {
		ws := cfg.Workspaces[name]
		if ws == nil || ws.ConfigLink == "" {
			continue
		}
		kind, err := ws.Kind()
		if err != nil {
			continue
		}
		file := filepath.Join(resolveWorkspacePath(config.WorkspacePathOrName(ws.Path, name), dir), DefaultConfigFile)
		if !drop(kind, file, ws.ConfigLink) {
			continue
		}
		unlinked := *ws
		unlinked.ConfigLink = ""
		// A forge workspace without a link would get a generated config instead.
		unlinked.ChildConfigMode = config.ChildConfigModeNone
		unlinkedCfg.Workspaces[name] = &unlinked
	}
	return &unlinkedCfg
}

// planRepositories plans the repositories list of node, reached through entry.
func (p configTreePlanner) planRepositories(ctx context.Context, node *config.ConfigNode, entry *config.Workspace) ([]reposync.Action, error) {
	flat, err := (FileSpecLoader{}).Load(ctx, node.Path)
	if err != nil {
		return nil, fmt.Errorf("failed to load repositories: %w", err)
	}
	if len(flat.Plan.Input.Repos) == 0 {
		return nil, nil
	}
	if err := applyWorkspaceStrategy(flat, entry, node.Parent.Config, p.strategy); err != nil {
		return nil, err
	}
	actions := keepActionsOffEnclosingConfigDirs(createActionsFromFlatConfig(flat.Plan, node.Dir), p.enclosingOf(node), node.Label, p.out)
	if node.ReadOnly {
		markActionsReadOnly(actions)
	}
	for i := range actions {
		actions[i].Workspace = node.Label
	}
	fmt.Fprintf(p.out, "  → Found %d repositories\n", len(actions))
	return actions, nil
}

// repoClaim is what the configs nearest to the root plan for one repository.
type repoClaim struct {
	node     *config.ConfigNode
	action   reposync.Action
	readOnly bool          // any config of the tree, near or far, says so
	rivals   []nodeActions // what other configs as near as node plan, one action each
}

// conflict returns a config as near as the claim's that plans the repository
// differently, or nil. Read-only access leaves one strategy, so then only the
// URL and the branch can differ.
func (c *repoClaim) conflict() *config.ConfigNode {
	for _, rival := range c.rivals {
		other := rival.actions[0]
		if c.readOnly {
			other.Strategy = c.action.Strategy
		}
		if !sameRepoPlan(c.action, other) {
			return rival.node
		}
	}
	return nil
}

// reconcileConfigTree joins the actions of all configs, listed nearest first.
// The config nearest to the root decides about a repository that several plan.
// Two configs at the same distance have no such order, so a repository they plan
// differently is left alone and reported. Entries of one config do have an
// order, and its first one counts.
func reconcileConfigTree(planned []nodeActions) ([]reposync.Action, []error) {
	claims, order := claimRepositories(planned)

	var conflicts []error
	dropped := make(map[string]bool)
	for _, key := range order {
		claim := claims[key]
		other := claim.conflict()
		if other == nil {
			continue
		}
		dropped[key] = true
		conflicts = append(conflicts, fmt.Errorf("repository %q is declared differently in %s and %s; it was not synced",
			claim.action.Repo.TargetPath, claim.node.Path, other.Path))
	}

	var actions []reposync.Action
	for _, p := range planned {
		for _, action := range p.actions {
			if key, ok := claimKey(action, p.node); ok {
				if dropped[key] {
					continue
				}
				if claims[key].readOnly && !action.ReadOnly {
					action.ReadOnly = true
					action.Strategy = reposync.StrategyPull
				}
			}
			actions = append(actions, action)
		}
	}
	return actions, conflicts
}

// claimRepositories collects what the configs, listed nearest first, plan for
// each repository. It returns the keys in the order they were first planned too.
func claimRepositories(planned []nodeActions) (claims map[string]*repoClaim, order []string) {
	claims = make(map[string]*repoClaim)
	for _, p := range planned {
		own := make(repoPaths)
		for _, action := range p.actions {
			key, ok := claimKey(action, p.node)
			if !ok {
				continue
			}
			claim := claims[key]
			if claim == nil {
				claim = &repoClaim{node: p.node, action: action}
				claims[key] = claim
				order = append(order, key)
			}
			claim.readOnly = claim.readOnly || action.ReadOnly
			if own[key] {
				continue
			}
			own[key] = true
			if claim.node != p.node && claim.node.Depth() == p.node.Depth() {
				claim.rivals = append(claim.rivals, nodeActions{p.node, []reposync.Action{action}})
			}
		}
	}
	return claims, order
}

// claimKey identifies the repository that action syncs. A deletion claims
// nothing: settleActions drops one that reaches a repository still listed.
func claimKey(action reposync.Action, node *config.ConfigNode) (string, bool) {
	if action.Type == reposync.ActionDelete || action.Repo.TargetPath == "" {
		return "", false
	}
	return accessPathKey(action.Repo.TargetPath, node.Dir), true
}

// sameRepoPlan reports whether two actions for one directory leave it in the
// same state.
func sameRepoPlan(a, b reposync.Action) bool {
	return a.Strategy == b.Strategy && a.Repo.Branch == b.Repo.Branch &&
		remoteIdentity(a.Repo.CloneURL) == remoteIdentity(b.Repo.CloneURL)
}

// remoteIdentity reduces a clone URL to host and path, so the SSH and HTTPS
// addresses of one repository compare equal. It serves comparison only, and
// drops any credentials. A local path stays as it is.
func remoteIdentity(raw string) string {
	trim := func(path string) string {
		return strings.TrimSuffix(strings.TrimRight(path, "/"), ".git")
	}
	raw = strings.TrimSpace(raw)
	if strings.Contains(raw, "://") {
		if u, err := url.Parse(raw); err == nil && u.Host != "" {
			return strings.ToLower(u.Hostname()) + "/" + trim(strings.TrimLeft(u.Path, "/"))
		}
		return trim(raw)
	}
	// scp syntax, host:path: the colon comes before any slash.
	host, path, ok := strings.Cut(raw, ":")
	if !ok || strings.Contains(host, "/") || filepath.VolumeName(raw) != "" {
		return trim(raw)
	}
	return strings.ToLower(host[strings.LastIndexByte(host, '@')+1:]) + "/" + trim(strings.TrimLeft(path, "/"))
}
