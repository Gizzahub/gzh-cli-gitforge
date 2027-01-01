// Copyright (c) 2025 Gizzahub
// SPDX-License-Identifier: MIT

package repository

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/gizzahub/gzh-cli-gitforge/internal/gitcmd"
)

// DirectoryStructure defines how clone destinations are organized.
type DirectoryStructure string

const (
	// StructureFlat clones all repos directly into target directory.
	// Example: github.com/user/repo → ./repo/.
	StructureFlat DirectoryStructure = "flat"

	// StructureUser organizes repos by user/org name.
	// Example: github.com/user/repo → ./user/repo/.
	StructureUser DirectoryStructure = "user"
)

// BulkCloneOptions configures the bulk clone operation.
type BulkCloneOptions struct {
	// URLs is the list of repository URLs to clone.
	URLs []string

	// Directory is the base directory for cloning (default: current directory).
	Directory string

	// Structure determines directory organization (flat or user).
	Structure DirectoryStructure

	// Strategy determines how to handle existing repositories.
	// Valid values: "skip" (default), "pull", "fetch", "force".
	Strategy UpdateStrategy

	// Branch is the branch to checkout after cloning.
	Branch string

	// Depth limits clone depth (0 = full clone).
	Depth int

	// SingleBranch clones only the target branch history (--single-branch).
	SingleBranch bool

	// Recursive initializes and clones submodules (--recurse-submodules).
	Recursive bool

	// Parallel is the number of concurrent operations.
	Parallel int

	// DryRun shows what would be done without doing it.
	DryRun bool

	// Verbose enables detailed output.
	Verbose bool

	// Logger for operation feedback.
	Logger Logger

	// ProgressCallback is called during bulk operations.
	ProgressCallback func(current, total int, repo string)
}

// resolveCloneStrategy returns the effective strategy.
// If strategy is empty, returns StrategySkip as default.
func resolveCloneStrategy(strategy UpdateStrategy) UpdateStrategy {
	if strategy != "" {
		return strategy
	}
	return StrategySkip
}

// BulkCloneResult contains the result of a bulk clone operation.
type BulkCloneResult struct {
	// TotalRequested is the number of URLs requested.
	TotalRequested int

	// TotalCloned is the number successfully cloned.
	TotalCloned int

	// TotalUpdated is the number successfully updated (when --update is used).
	TotalUpdated int

	// TotalSkipped is the number skipped (already exists, no --update).
	TotalSkipped int

	// TotalFailed is the number that failed.
	TotalFailed int

	// Duration is the total operation time.
	Duration time.Duration

	// Repositories contains individual results.
	Repositories []RepositoryCloneResult

	// Summary contains counts by status.
	Summary map[string]int
}

// RepositoryCloneResult represents the result for a single repository.
type RepositoryCloneResult struct {
	// URL is the repository URL.
	URL string

	// Path is the local path where it was cloned.
	Path string

	// RelativePath is the path relative to the base directory.
	RelativePath string

	// Status is the operation status.
	Status string // "cloned", "updated", "skipped", "error", "would-clone", "would-update"

	// Branch is the checked out branch.
	Branch string

	// Duration is how long the operation took.
	Duration time.Duration

	// Error is set if the operation failed.
	Error error
}

// GetStatus implements statusGetter for generic summary calculation.
func (r RepositoryCloneResult) GetStatus() string {
	return r.Status
}

// BulkClone clones multiple repositories in parallel.
func (c *client) BulkClone(ctx context.Context, opts BulkCloneOptions) (*BulkCloneResult, error) {
	startTime := time.Now()

	// Set defaults
	if opts.Parallel <= 0 {
		opts.Parallel = DefaultBulkParallel
	}
	if opts.Directory == "" {
		opts.Directory = "."
	}
	if opts.Structure == "" {
		opts.Structure = StructureFlat
	}

	logger := opts.Logger
	if logger == nil {
		logger = &noopLogger{}
	}

	result := &BulkCloneResult{
		TotalRequested: len(opts.URLs),
		Repositories:   make([]RepositoryCloneResult, 0, len(opts.URLs)),
	}

	if len(opts.URLs) == 0 {
		result.Duration = time.Since(startTime)
		result.Summary = make(map[string]int)
		return result, nil
	}

	// Create work channel and results channel
	type workItem struct {
		index int
		url   string
	}

	workChan := make(chan workItem, len(opts.URLs))
	resultsChan := make(chan RepositoryCloneResult, len(opts.URLs))

	// Start workers
	var wg sync.WaitGroup
	for i := 0; i < opts.Parallel; i++ {
		wg.Go(func() {
			for work := range workChan {
				select {
				case <-ctx.Done():
					resultsChan <- RepositoryCloneResult{
						URL:    work.url,
						Status: "skipped",
						Error:  ctx.Err(),
					}
					return
				default:
					res := c.cloneSingleRepo(ctx, work.url, opts, logger)
					resultsChan <- res
				}
			}
		})
	}

	// Send work
	for i, url := range opts.URLs {
		if opts.ProgressCallback != nil {
			opts.ProgressCallback(i+1, len(opts.URLs), url)
		}
		workChan <- workItem{index: i, url: url}
	}
	close(workChan)

	// Collect results in background
	go func() {
		wg.Wait()
		close(resultsChan)
	}()

	// Gather results
	for res := range resultsChan {
		result.Repositories = append(result.Repositories, res)

		switch res.Status {
		case "cloned", "would-clone":
			result.TotalCloned++
		case "updated", "would-update", "pulled", "rebased", "fetched":
			result.TotalUpdated++
		case "skipped":
			result.TotalSkipped++
		case "error", "dirty":
			result.TotalFailed++
		}
	}

	result.Duration = time.Since(startTime)
	result.Summary = calculateSummaryGeneric(result.Repositories)

	return result, nil
}

// cloneSingleRepo clones or updates a single repository.
func (c *client) cloneSingleRepo(ctx context.Context, url string, opts BulkCloneOptions, logger Logger) RepositoryCloneResult {
	startTime := time.Now()

	// Determine destination path
	destination, err := c.resolveCloneDestination(url, opts.Directory, opts.Structure)
	if err != nil {
		return RepositoryCloneResult{
			URL:      url,
			Status:   "error",
			Duration: time.Since(startTime),
			Error:    err,
		}
	}

	relPath, err := filepath.Rel(opts.Directory, destination)
	if err != nil || relPath == "" {
		relPath = filepath.Base(destination)
	}

	// Determine strategy
	strategy := resolveCloneStrategy(opts.Strategy)

	// Dry run mode
	if opts.DryRun {
		exists, isGitRepo, _ := checkTargetDirectory(destination) //nolint:errcheck // dry-run path: stat error treated as non-existent; no real risk
		if exists && isGitRepo {
			if strategy != StrategySkip {
				return RepositoryCloneResult{
					URL:          url,
					Path:         destination,
					RelativePath: relPath,
					Status:       "would-update",
					Duration:     time.Since(startTime),
				}
			}
			return RepositoryCloneResult{
				URL:          url,
				Path:         destination,
				RelativePath: relPath,
				Status:       "skipped",
				Duration:     time.Since(startTime),
			}
		}
		return RepositoryCloneResult{
			URL:          url,
			Path:         destination,
			RelativePath: relPath,
			Status:       "would-clone",
			Duration:     time.Since(startTime),
		}
	}

	// Use CloneOrUpdate for the actual operation
	cloneOpts := CloneOrUpdateOptions{
		URL:          url,
		Destination:  destination,
		Strategy:     strategy,
		Branch:       opts.Branch,
		Depth:        opts.Depth,
		SingleBranch: opts.SingleBranch,
		Recursive:    opts.Recursive,
		Logger:       logger,
	}

	cloneResult, err := c.CloneOrUpdate(ctx, cloneOpts)
	if err != nil {
		return RepositoryCloneResult{
			URL:          url,
			Path:         destination,
			RelativePath: relPath,
			Status:       "error",
			Duration:     time.Since(startTime),
			Error:        err,
		}
	}

	// Map CloneOrUpdate action to our status
	status := cloneResult.Action
	branch := ""
	if cloneResult.Repository != nil {
		info, _ := c.GetInfo(ctx, cloneResult.Repository) //nolint:errcheck // branch is optional metadata; GetInfo error leaves branch empty
		if info != nil {
			branch = info.Branch
		}
	}

	return RepositoryCloneResult{
		URL:          url,
		Path:         destination,
		RelativePath: relPath,
		Status:       status,
		Branch:       branch,
		Duration:     time.Since(startTime),
	}
}

// resolveCloneDestination determines the destination path based on URL and structure.
func (c *client) resolveCloneDestination(url, baseDir string, structure DirectoryStructure) (string, error) {
	repoName, err := ExtractRepoNameFromURL(url)
	if err != nil {
		return "", err
	}

	switch structure {
	case StructureFlat:
		// Clone all repos directly into target directory
		return filepath.Join(baseDir, repoName), nil

	case StructureUser:
		// Extract user/org from URL
		userName := extractUserFromURL(url)
		if userName != "" {
			return filepath.Join(baseDir, userName, repoName), nil
		}
		// Fallback to flat if can't extract user
		return filepath.Join(baseDir, repoName), nil

	default:
		return filepath.Join(baseDir, repoName), nil
	}
}

// extractUserFromURL extracts the user/organization name from a Git URL.
// Credentials in the URL never become part of the name. Without them the same
// URL gives the same name.
func extractUserFromURL(url string) string {
	user := userFromURL(url)
	shown := gitcmd.RedactURL(strings.TrimSpace(url))
	if userFromURL(shown) == user && !gitcmd.HasTokenParam(url) {
		return user
	}

	// Cut the query from the redacted URL first, because StripURLSecrets also
	// drops the scheme that userFromURL goes by.
	if end := strings.IndexAny(shown, "?#"); end >= 0 {
		shown = shown[:end]
	}
	user = userFromURL(shown)
	if strings.Contains(user, "***") {
		user = userFromURL(gitcmd.StripURLSecrets(strings.TrimSpace(url)))
	}
	if strings.Contains(user, "***") {
		return ""
	}
	return user
}

// userFromURL returns the user part of the URL as it is written.
func userFromURL(url string) string {
	url = strings.TrimSpace(url)

	// Remove .git suffix
	url = strings.TrimSuffix(url, ".git")

	var pathPart string

	if strings.HasPrefix(url, "http://") || strings.HasPrefix(url, "https://") {
		// https://github.com/user/repo → extract user/repo part
		parts := strings.Split(url, "/")
		if len(parts) >= 5 {
			// [https:, , github.com, user, repo]
			pathPart = parts[len(parts)-2] + "/" + parts[len(parts)-1]
		}
	} else if strings.Contains(url, "@") && strings.Contains(url, ":") {
		// git@github.com:user/repo
		colonIdx := strings.LastIndex(url, ":")
		if colonIdx > 0 && colonIdx < len(url)-1 {
			pathPart = url[colonIdx+1:]
		}
	}

	if pathPart == "" {
		return ""
	}

	// Split path to get user
	parts := strings.Split(pathPart, "/")
	if len(parts) >= 2 {
		return parts[0]
	}

	return ""
}
