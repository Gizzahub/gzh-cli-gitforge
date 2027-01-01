// Copyright (c) 2025 Gizzahub
// SPDX-License-Identifier: MIT

package reposync

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/gizzahub/gzh-cli-gitforge/pkg/provider"
)

// ForgeProvider defines the minimal interface required from gitforge providers.
// This allows git-sync to work with any gitforge provider without importing
// the entire gitforge package directly in the core reposync package.
type ForgeProvider interface {
	Name() string
	ListOrganizationRepos(ctx context.Context, org string) ([]*provider.Repository, error)
	ListUserRepos(ctx context.Context, user string) ([]*provider.Repository, error)
}

// ForgePlannerConfig configures the ForgePlanner behavior.
type ForgePlannerConfig struct {
	// TargetPath is the base directory for cloning repositories
	TargetPath string

	// Organization is the org/group to sync from
	Organization string

	// IsUser indicates if Organization is actually a user (for ListUserRepos)
	IsUser bool

	// IncludeArchived includes archived repositories
	IncludeArchived bool

	// IncludeForks includes forked repositories
	IncludeForks bool

	// IncludePrivate includes private repositories
	IncludePrivate bool

	// CloneProto is the clone protocol: ssh, https
	CloneProto string

	// SSHPort is the custom SSH port (0 = default 22)
	SSHPort int

	// IncludeSubgroups includes subgroups (GitLab only)
	IncludeSubgroups bool

	// SubgroupMode is flat (dash-separated) or nested (directories)
	SubgroupMode string

	// FlatSeparator is the separator for flat mode (default: "-")
	// Examples: "-", "_", ".", "" (empty = no separator)
	// Invalid characters: / \ : * ? " < > |
	FlatSeparator string

	// Branch is the branch to checkout after clone/update (comma-separated fallback list)
	Branch string

	// Auth contains authentication settings for clone operations
	Auth AuthConfig

	// Metadata filters
	FilterLanguages     []string  // Filter by language (lowercase)
	FilterMinStars      int       // Minimum star count
	FilterMaxStars      int       // Maximum star count (0 = unlimited)
	FilterLastPushAfter time.Time // Only include repos pushed after this time

	// Name/path regex filters
	FilterIncludePatterns []string // Include repos whose name or full name matches
	FilterExcludePatterns []string // Exclude repos whose name or full name matches
}

// ForgePlanner produces a Plan by querying a gitforge Provider.
type ForgePlanner struct {
	provider ForgeProvider
	config   ForgePlannerConfig
}

// NewForgePlanner creates a new ForgePlanner with the given provider and config.
func NewForgePlanner(fp ForgeProvider, config ForgePlannerConfig) *ForgePlanner {
	// Validate flat separator for filesystem safety
	if config.SubgroupMode == "flat" && config.FlatSeparator != "" {
		if !isValidFlatSeparator(config.FlatSeparator) {
			// Fall back to default separator for safety
			config.FlatSeparator = "-"
		}
	}

	return &ForgePlanner{
		provider: fp,
		config:   config,
	}
}

// isValidFlatSeparator checks if the separator is safe for filesystem use.
func isValidFlatSeparator(sep string) bool {
	// Invalid characters that could cause filesystem issues
	invalidChars := []string{"/", "\\", ":", "*", "?", "\"", "<", ">", "|"}
	for _, invalid := range invalidChars {
		if strings.Contains(sep, invalid) {
			return false
		}
	}
	return true
}

// Plan implements the Planner interface.
// It queries the provider for repositories and creates a plan based on local state.
func (p *ForgePlanner) Plan(ctx context.Context, req PlanRequest) (Plan, error) {
	// Fetch repositories from the provider
	var repos []*provider.Repository
	var err error

	if p.config.IsUser {
		repos, err = p.provider.ListUserRepos(ctx, p.config.Organization)
	} else {
		repos, err = p.provider.ListOrganizationRepos(ctx, p.config.Organization)
	}

	if err != nil {
		return Plan{}, fmt.Errorf("failed to list repositories: %w", err)
	}

	// Filter repositories based on config
	filteredRepos, err := p.filterRepos(repos)
	if err != nil {
		return Plan{}, fmt.Errorf("filter repositories: %w", err)
	}

	if len(filteredRepos) == 0 {
		return Plan{}, nil
	}

	// Convert to RepoSpecs and determine actions
	defaultStrategy := req.Options.DefaultStrategy
	if defaultStrategy == "" {
		defaultStrategy = DefaultStrategy
	}

	actions := make([]Action, 0, len(filteredRepos))

	for _, repo := range filteredRepos {
		repoSpec, err := p.toRepoSpec(repo)
		if err != nil {
			return Plan{}, err
		}

		// Check if repository exists locally
		targetPath := repoSpec.TargetPath
		gitDir := filepath.Join(targetPath, ".git")

		var actionType ActionType
		var reason string

		if _, err := os.Stat(gitDir); os.IsNotExist(err) {
			actionType = ActionClone
			reason = "repository not present locally"
		} else {
			actionType = ActionUpdate
			reason = "repository exists, will update"
		}

		strategy := repoSpec.Strategy
		if strategy == "" {
			strategy = defaultStrategy
		}

		actions = append(actions, Action{
			Repo:      repoSpec,
			Type:      actionType,
			Strategy:  strategy,
			Reason:    reason,
			PlannedBy: "forge:" + p.provider.Name(),
		})
	}

	// Handle orphan cleanup if enabled
	if req.Options.CleanupOrphans && len(req.Options.Roots) > 0 {
		orphanActions, err := p.planOrphanCleanup(repos, req.Options.Roots)
		if err != nil {
			return Plan{}, err
		}
		actions = append(actions, orphanActions...)
	}

	return Plan{Actions: actions}, nil
}

// filterRepos filters repositories based on configuration.
func (p *ForgePlanner) filterRepos(repos []*provider.Repository) ([]*provider.Repository, error) {
	patternFilter, err := NewRepositoryPatternFilter(p.config.FilterIncludePatterns, p.config.FilterExcludePatterns)
	if err != nil {
		return nil, err
	}

	filtered := make([]*provider.Repository, 0, len(repos))

	for _, repo := range repos {
		// Skip archived repos unless configured to include
		if repo.Archived && !p.config.IncludeArchived {
			continue
		}

		// Skip forks unless configured to include
		if repo.Fork && !p.config.IncludeForks {
			continue
		}

		// Skip private repos unless configured to include
		if repo.Private && !p.config.IncludePrivate {
			continue
		}

		// Language filter
		if len(p.config.FilterLanguages) > 0 {
			repoLang := strings.ToLower(repo.Language)
			if repoLang == "" || !containsStringSlice(p.config.FilterLanguages, repoLang) {
				continue
			}
		}

		// Stars filter (minimum)
		if p.config.FilterMinStars > 0 && repo.Stars < p.config.FilterMinStars {
			continue
		}

		// Stars filter (maximum, 0 = unlimited)
		if p.config.FilterMaxStars > 0 && repo.Stars > p.config.FilterMaxStars {
			continue
		}

		// Activity filter (last push)
		if !p.config.FilterLastPushAfter.IsZero() && repo.PushedAt.Before(p.config.FilterLastPushAfter) {
			continue
		}

		// Name/full name regex filters
		if !patternFilter.Match(repo) {
			continue
		}

		filtered = append(filtered, repo)
	}

	return filtered, nil
}

// containsStringSlice checks if slice contains the target string.
func containsStringSlice(slice []string, target string) bool {
	return slices.Contains(slice, target)
}

// toRepoSpec converts a provider.Repository to a RepoSpec.
func (p *ForgePlanner) toRepoSpec(repo *provider.Repository) (RepoSpec, error) {
	// Select clone URL based on protocol
	cloneURL := repo.CloneURL // default: HTTPS
	if p.config.CloneProto == "ssh" && repo.SSHURL != "" {
		cloneURL = repo.SSHURL
	}

	// Build target path based on subgroup mode
	targetPath, err := p.buildTargetPath(repo)
	if err != nil {
		return RepoSpec{}, err
	}

	// Copy auth config with provider name for URL injection
	auth := p.config.Auth
	auth.Provider = p.provider.Name()
	auth.SSHPort = p.config.SSHPort

	return RepoSpec{
		Name:       repo.Name,
		Provider:   p.provider.Name(),
		CloneURL:   cloneURL,
		TargetPath: targetPath,
		Branch:     p.config.Branch,
		Auth:       auth,
	}, nil
}

// buildTargetPath constructs the target path based on subgroup mode. It fails
// when the names supplied by the forge would place the repository outside the
// target directory.
func (p *ForgePlanner) buildTargetPath(repo *provider.Repository) (string, error) {
	relPath := p.relativeTargetPath(repo)
	if err := ValidateForgeRepoPath(repo, relPath); err != nil {
		return "", err
	}
	return filepath.Join(p.config.TargetPath, relPath), nil
}

// relativeTargetPath returns the unvalidated repository path below the target
// directory.
func (p *ForgePlanner) relativeTargetPath(repo *provider.Repository) string {
	// Use FullName for subgroup handling (e.g., "parent-group/subgroup/repo")
	projectPath := repo.FullName

	// If not including subgroups or mode is empty, use simple name
	if !p.config.IncludeSubgroups || p.config.SubgroupMode == "" {
		return repo.Name
	}

	// Strip organization prefix from projectPath
	// Example: "notes/repo" -> "repo", "notes/subgroup/repo" -> "subgroup/repo"
	subPath := p.stripOrgPrefix(projectPath)

	switch p.config.SubgroupMode {
	case "flat":
		// Replace / with configured separator for flat structure
		// Default separator: "-"
		// Example: "subgroup/repo" -> "subgroup-repo" (or "subgroup_repo" with "_")
		separator := p.config.FlatSeparator
		if separator == "" {
			separator = "-" // default for backward compatibility
		}
		return strings.ReplaceAll(subPath, "/", separator)

	case "nested":
		// Keep directory structure
		// Example: "subgroup/repo" -> "subgroup/repo"
		return subPath

	default:
		// Default to repo name only
		return repo.Name
	}
}

// stripOrgPrefix removes the organization prefix from FullName.
// Example: "org/repo" -> "repo", "org/sub/repo" -> "sub/repo".
func (p *ForgePlanner) stripOrgPrefix(fullName string) string {
	// Split by / and remove first component (organization)
	parts := strings.Split(fullName, "/")
	if len(parts) <= 1 {
		return fullName // No organization prefix
	}

	// If organization matches, strip it
	if parts[0] == p.config.Organization {
		return strings.Join(parts[1:], "/")
	}

	// Fallback: strip first component anyway (might be parent group)
	return strings.Join(parts[1:], "/")
}

// planOrphanCleanup identifies directories that should be deleted. It fails
// without planning any deletion when a repository has no valid target path,
// because the set of expected directories would then be incomplete. It fails the
// same way when a root does not say which directory is meant: the entries would
// be listed in one directory and deleted from another.
//
// Only the direct children of each root are candidates. A directory that
// contains an expected repository, such as a subgroup in nested mode, is kept
// whole: an orphan next to that repository is not reported.
func (p *ForgePlanner) planOrphanCleanup(repos []*provider.Repository, roots []string) ([]Action, error) {
	for _, root := range roots {
		if err := checkCleanupPath(root); err != nil {
			return nil, fmt.Errorf("orphan cleanup root: %w", err)
		}
	}

	keepNames, err := p.expectedTopLevelNames(repos)
	if err != nil {
		return nil, err
	}
	keepDirs, err := p.expectedDirs(repos)
	if err != nil {
		return nil, err
	}

	var deleteActions []Action

	for _, root := range roots {
		entries, err := os.ReadDir(root)
		if err != nil {
			continue // Skip if we can't read the directory
		}

		for _, entry := range entries {
			// Skip non-directories and dot-directories
			if !entry.IsDir() || entry.Name()[0] == '.' {
				continue
			}

			if _, ok := keepNames[entry.Name()]; ok {
				continue
			}
			dirPath := filepath.Join(root, entry.Name())
			same, err := isAnyOf(dirPath, keepDirs)
			if err != nil {
				return nil, err
			}
			if same {
				continue
			}

			reason := "orphan: not in organization repository list"
			gitDir := filepath.Join(dirPath, ".git")
			if _, err := os.Stat(gitDir); err != nil {
				// No .git — likely a leftover from a partial deletion
				reason = "orphan: leftover directory (no .git)"
			}

			deleteActions = append(deleteActions, Action{
				Repo: RepoSpec{
					Name:       entry.Name(),
					TargetPath: dirPath,
				},
				Type:      ActionDelete,
				Reason:    reason,
				PlannedBy: "forge:" + p.provider.Name(),
			})
		}
	}

	return deleteActions, nil
}

// expectedTopLevelNames returns the names directly below a root that orphan
// cleanup must keep. It uses the full forge repository list: name filters limit
// sync targets, but must not make valid forge repositories look like orphans.
//
// Each repository contributes the first element of its path, which is the
// repository itself or the subgroup that contains it, and the last element. The
// last element keeps a checkout made at the top level before the user switched
// to nested mode, which may hold uncommitted work.
func (p *ForgePlanner) expectedTopLevelNames(repos []*provider.Repository) (map[string]struct{}, error) {
	names := make(map[string]struct{}, len(repos))
	for _, repo := range repos {
		// Validates the path; the relative form is used below.
		if _, err := p.buildTargetPath(repo); err != nil {
			return nil, err
		}
		relPath := filepath.ToSlash(filepath.Clean(p.relativeTargetPath(repo)))
		first, _, _ := strings.Cut(relPath, "/")
		names[first] = struct{}{}
		names[path.Base(relPath)] = struct{}{}
	}
	return names, nil
}

// maxLinkHops bounds the symbolic links followed for one path, so that a link
// loop ends in an error.
const maxLinkHops = 255

// expectedDirs returns every existing directory on the way to an expected
// repository, including the directories that symbolic links pass through.
// Deleting any of them would delete the repository or make it unreachable.
func (p *ForgePlanner) expectedDirs(repos []*provider.Repository) ([]os.FileInfo, error) {
	// Cleaned like buildTargetPath does, so that both name the same directory.
	base, err := walkablePath(p.config.TargetPath)
	if err != nil {
		return nil, fmt.Errorf("resolve target directory before orphan cleanup: %w", err)
	}

	dirs := make(map[string]os.FileInfo) // by physical path
	for _, repo := range repos {
		relPath := filepath.Clean(p.relativeTargetPath(repo))
		for _, expected := range []string{relPath, filepath.Base(relPath)} {
			if err := collectDirs(dirs, base+string(filepath.Separator)+expected); err != nil {
				return nil, fmt.Errorf("resolve expected directory before orphan cleanup: %w", err)
			}
		}
	}
	return slices.Collect(maps.Values(dirs)), nil
}

// walkablePath returns the cleaned name as an absolute path for collectDirs. The
// working directory is not merged lexically: ".." after a symbolic link must
// leave the directory the link points to.
func walkablePath(name string) (string, error) {
	name = filepath.Clean(name)
	if runtime.GOOS == "windows" {
		// Windows itself resolves ".." lexically and knows drive-relative paths.
		return filepath.Abs(name)
	}
	if filepath.IsAbs(name) {
		return name, nil
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	return cwd + string(filepath.Separator) + name, nil
}

// collectDirs walks the absolute path like the operating system does and adds
// every directory it enters to dirs. It stops without an error where the path
// no longer exists.
func collectDirs(dirs map[string]os.FileInfo, name string) error {
	separator := string(filepath.Separator)
	volume := filepath.VolumeName(name)
	current := volume + separator
	pending := strings.Split(name[len(volume):], separator)

	for hops := 0; len(pending) > 0; {
		element := pending[0]
		pending = pending[1:]
		switch element {
		case "", ".":
			continue
		case "..":
			current = filepath.Dir(current) // current is physical
			continue
		}

		next := filepath.Join(current, element)
		info, err := os.Lstat(next)
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			return nil
		}
		if err != nil {
			return err
		}

		// Windows reports a junction as an irregular file.
		if info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			link, err := os.Readlink(next)
			if err == nil {
				hops++
				if hops > maxLinkHops {
					return fmt.Errorf("too many symbolic links: %s", name)
				}
				link = filepath.FromSlash(link)
				if linkVolume := filepath.VolumeName(link); linkVolume != "" {
					current = linkVolume + separator
					link = link[len(linkVolume):]
				} else if strings.HasPrefix(link, separator) {
					current = filepath.VolumeName(current) + separator
				}
				pending = append(strings.Split(link, separator), pending...)
				continue
			}
			if info.Mode()&os.ModeSymlink != 0 {
				return err
			}
		}

		dirs[next] = info
		current = next
	}
	return nil
}

// isAnyOf reports whether dirPath is the same directory as one of dirs. The
// names can differ on a case-insensitive file system or through a symbolic link.
func isAnyOf(dirPath string, dirs []os.FileInfo) (bool, error) {
	info, err := os.Stat(dirPath)
	if errors.Is(err, os.ErrNotExist) {
		return true, nil // Already gone, nothing to delete
	}
	if err != nil {
		return false, fmt.Errorf("check directory before orphan cleanup: %w", err)
	}
	for _, dir := range dirs {
		if os.SameFile(info, dir) {
			return true, nil
		}
	}
	return false, nil
}

// Describe returns a description of the planner configuration.
func (p *ForgePlanner) Describe(req PlanRequest) string {
	strategy := req.Options.DefaultStrategy
	if strategy == "" {
		strategy = DefaultStrategy
	}

	targetType := "organization"
	if p.config.IsUser {
		targetType = "user"
	}

	return fmt.Sprintf("forge plan for %s %s/%s (target=%s, strategy=%s)",
		p.provider.Name(), targetType, p.config.Organization, p.config.TargetPath, strategy)
}
