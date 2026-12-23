// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package repository

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"
)

// BulkCleanOptions configures bulk git clean operations.
type BulkCleanOptions struct {
	// Directory is the root directory to scan for repositories
	Directory string

	// Parallel is the number of concurrent workers (default: 10)
	Parallel int

	// MaxDepth is the maximum directory depth to scan (default: 10)
	MaxDepth int

	// DryRun performs simulation without actual deletion (default: true)
	DryRun bool

	// Confirmed is the dry-run result the user agreed to. When set, a
	// repository whose files to remove differ from it is left alone. That
	// includes the files inside the directories it lists.
	Confirmed *BulkCleanResult

	// RemoveDirectories also removes untracked directories (-d flag)
	RemoveDirectories bool

	// RemoveIgnored removes ignored files in addition to untracked (-x flag)
	RemoveIgnored bool

	// OnlyIgnored removes only ignored files, not untracked (-X flag)
	OnlyIgnored bool

	// ExcludePatterns are patterns to exclude from cleaning (-e flag)
	ExcludePatterns []string

	// IncludeSubmodules includes git submodules in the scan (default: false)
	IncludeSubmodules bool

	// IncludePattern is a regex pattern for repositories to include
	IncludePattern string

	// ExcludePattern is a regex pattern for repositories to exclude
	ExcludePattern string

	// Selection restricts the operation to listed repositories; the zero
	// value selects every scanned repository.
	Selection RepoSelection

	// Logger for operation feedback
	Logger Logger

	// ProgressCallback is called for each processed repository
	ProgressCallback func(current, total int, repo string)
}

// BulkCleanResult contains the results of a bulk clean operation.
type BulkCleanResult struct {
	// TotalScanned is the number of repositories found
	TotalScanned int

	// TotalProcessed is the number of repositories processed
	TotalProcessed int

	// Repositories contains individual repository results
	Repositories []RepositoryCleanResult

	// Duration is the total operation time
	Duration time.Duration

	// Summary contains status counts
	Summary map[string]int

	// TotalFiles is the total number of files removed/would-remove across all repos
	TotalFiles int
}

// RepositoryCleanResult represents the result for a single repository clean.
type RepositoryCleanResult struct {
	// Path is the repository path
	Path string

	// RelativePath is the path relative to scan root
	RelativePath string

	// Status is the operation status
	Status string

	// Message is a human-readable status message
	Message string

	// Error if the operation failed
	Error error

	// Duration is how long this repository took to process
	Duration time.Duration

	// Branch is the current branch name
	Branch string

	// FilesRemoved is the list of files removed or would be removed
	FilesRemoved []string

	// FilesCount is the number of files removed or would be removed
	FilesCount int

	// state identifies what a dry run found on disk under FilesRemoved.
	// stateErr says why it is unknown; only a confirmed deletion needs it.
	state    [sha256.Size]byte
	stateErr error
}

// GetStatus returns the status for summary calculation.
func (r RepositoryCleanResult) GetStatus() string { return r.Status }

// BulkClean scans for repositories and removes untracked/ignored files in parallel.
func (c *client) BulkClean(ctx context.Context, opts BulkCleanOptions) (*BulkCleanResult, error) {
	startTime := time.Now()

	// Initialize common settings
	common, err := initializeBulkOperation(
		opts.Directory,
		opts.Parallel,
		opts.MaxDepth,
		opts.IncludeSubmodules,
		opts.IncludePattern,
		opts.ExcludePattern,
		opts.Selection,
		opts.Logger,
	)
	if err != nil {
		return nil, err
	}

	// Update opts with initialized values
	opts.Directory = common.Directory
	opts.Parallel = common.Parallel
	opts.MaxDepth = common.MaxDepth
	opts.Logger = common.Logger

	// Scan and filter repositories
	filteredRepos, totalScanned, err := c.scanAndFilterRepositories(ctx, common)
	if err != nil {
		return nil, err
	}

	// Handle empty result
	if len(filteredRepos) == 0 {
		return &BulkCleanResult{
			TotalScanned:   totalScanned,
			TotalProcessed: 0,
			Repositories:   []RepositoryCleanResult{},
			Duration:       time.Since(startTime),
			Summary:        map[string]int{},
		}, nil
	}

	// Process repositories in parallel
	results, err := c.processCleanRepositories(ctx, opts.Directory, filteredRepos, opts, common.Logger)
	if err != nil {
		return nil, fmt.Errorf("failed to process repositories: %w", err)
	}

	// Calculate summary and totals
	summary := calculateSummaryGeneric(results)
	totalFiles := 0
	for _, r := range results {
		totalFiles += r.FilesCount
	}

	return &BulkCleanResult{
		TotalScanned:   totalScanned,
		TotalProcessed: len(filteredRepos),
		Repositories:   results,
		Duration:       time.Since(startTime),
		Summary:        summary,
		TotalFiles:     totalFiles,
	}, nil
}

var errCleanFilesChanged = errors.New("the files to remove are not the ones that were confirmed")

// covers returns an error unless this result found the same files for one
// repository.
func (r *BulkCleanResult) covers(repoPath string, files []string, state [sha256.Size]byte) error {
	var confirmed RepositoryCleanResult
	for i := range r.Repositories {
		if r.Repositories[i].Path == repoPath {
			confirmed = r.Repositories[i]
		}
	}
	if confirmed.stateErr != nil {
		return confirmed.stateErr
	}
	if !slices.Equal(files, confirmed.FilesRemoved) || state != confirmed.state {
		return errCleanFilesChanged
	}
	return nil
}

// processCleanRepositories processes repositories in parallel for cleaning.
func (c *client) processCleanRepositories(ctx context.Context, rootDir string, repos []string, opts BulkCleanOptions, logger Logger) ([]RepositoryCleanResult, error) {
	results := make([]RepositoryCleanResult, len(repos))

	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(opts.Parallel)

	for i, repoPath := range repos {
		g.Go(func() error {
			if opts.ProgressCallback != nil {
				opts.ProgressCallback(i+1, len(repos), repoPath)
			}

			result := c.processCleanRepository(gctx, rootDir, repoPath, opts, logger)
			results[i] = result

			return nil
		})
	}

	if err := g.Wait(); err != nil {
		return nil, err
	}

	return results, nil
}

// processCleanRepository processes a single repository clean operation.
func (c *client) processCleanRepository(ctx context.Context, rootDir, repoPath string, opts BulkCleanOptions, logger Logger) RepositoryCleanResult {
	startTime := time.Now()

	result := RepositoryCleanResult{
		Path:         repoPath,
		RelativePath: getRelativePath(rootDir, repoPath),
		FilesRemoved: []string{},
	}

	// Open repository
	repo, err := c.Open(ctx, repoPath)
	if err != nil {
		result.Status = StatusError
		result.Message = "Failed to open repository"
		result.Error = err
		result.Duration = time.Since(startTime)
		return result
	}

	// Get repository info for branch name
	info, err := c.GetInfo(ctx, repo)
	if err == nil {
		result.Branch = info.Branch
	}

	fail := func(message string, err error) RepositoryCleanResult {
		result.Status = StatusError
		result.Message = message
		result.Error = err
		result.Duration = time.Since(startTime)
		return result
	}

	if !opts.DryRun && opts.Confirmed != nil {
		// Checked per repository, right before its deletion: the prompt may
		// have been open for hours, and a bulk run takes a while too.
		listed, err := c.gitClean(ctx, repoPath, "-n", opts)
		if err != nil {
			return fail("git clean failed", err)
		}
		state, err := c.readFileState(ctx, repoPath, listed)
		if err == nil {
			err = opts.Confirmed.covers(repoPath, listed, state)
		}
		if errors.Is(err, errCleanFilesChanged) {
			return fail("Files changed since the confirmation", err)
		}
		if err != nil {
			return fail("Files cannot be compared with the confirmed ones", err)
		}
		if len(listed) == 0 {
			result.Status = StatusNothingToClean
			result.Message = "Nothing to clean"
			result.Duration = time.Since(startTime)
			return result
		}
	}

	mode := "-f"
	if opts.DryRun {
		mode = "-n"
	}
	files, err := c.gitClean(ctx, repoPath, mode, opts)
	if err != nil {
		return fail("git clean failed", err)
	}
	if opts.DryRun {
		result.state, result.stateErr = c.readFileState(ctx, repoPath, files)
	}
	result.FilesRemoved = files
	result.FilesCount = len(files)

	// Determine status
	switch {
	case len(files) == 0:
		result.Status = StatusNothingToClean
		result.Message = "Nothing to clean"
	case opts.DryRun:
		result.Status = StatusWouldClean
		result.Message = fmt.Sprintf("Would remove %d file(s)", len(files))
	default:
		result.Status = StatusCleaned
		result.Message = fmt.Sprintf("Removed %d file(s)", len(files))
	}

	result.Duration = time.Since(startTime)

	if len(files) > 0 {
		logger.Info("repository cleaned",
			"path", result.RelativePath,
			"files", result.FilesCount,
			"dry-run", opts.DryRun)
	}

	return result
}

// readFileState returns a digest of what is on disk under the paths that git
// clean named.
func (c *client) readFileState(ctx context.Context, repoPath string, files []string) (state [sha256.Size]byte, err error) {
	if len(files) == 0 {
		return state, nil
	}
	base, err := c.cleanBase(ctx, repoPath)
	if err != nil {
		return state, err
	}
	digest := sha256.New()
	for _, file := range files {
		if err := writeFileState(ctx, digest, base, file); err != nil {
			return state, fmt.Errorf("read the files to remove: %w", err)
		}
	}
	digest.Sum(state[:0])
	return state, nil
}

// cleanBase returns the directory that the names git clean prints start from.
// With core.worktree the work tree can be somewhere else; git then works from
// its top.
func (c *client) cleanBase(ctx context.Context, repoPath string) (string, error) {
	result, err := c.executor.Run(ctx, repoPath, "rev-parse", "--is-inside-work-tree", "--show-toplevel")
	if err != nil {
		return "", err
	}
	inside, top, ok := strings.Cut(result.Stdout, "\n")
	if result.ExitCode != 0 || !ok {
		return "", fmt.Errorf("find the work tree: exit code %d: %s", result.ExitCode, result.Stderr)
	}
	if strings.TrimSpace(inside) == "true" {
		return repoPath, nil
	}
	return filepath.FromSlash(strings.TrimRight(top, "\r\n")), nil
}

// writeFileState writes the name, type and mode of everything under a path that
// git clean named, and the size and modification time of what is no directory.
// Git names a directory only when it removes all of it, so nothing is left out.
func writeFileState(ctx context.Context, w io.Writer, base, name string) error {
	if strings.HasPrefix(name, `"`) {
		// Git quotes unusual names like a C string.
		unquoted, err := strconv.Unquote(name)
		if err != nil {
			return fmt.Errorf("unquote %s: %w", name, err)
		}
		name = unquoted
	}
	root := filepath.Join(base, filepath.FromSlash(name))
	return filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var info fs.FileInfo
		if err == nil {
			info, err = entry.Info()
		}
		if errors.Is(err, fs.ErrNotExist) && path != root {
			return nil // Removed since its directory was read.
		}
		if err != nil {
			return err
		}
		var size, modified int64
		if !info.IsDir() {
			size, modified = info.Size(), info.ModTime().UnixNano()
		}
		_, err = fmt.Fprintf(w, "%s\x00%v %d %d\x00", path, info.Mode(), size, modified)
		return err
	})
}

// gitClean runs git clean with mode -n or -f and returns the files it names.
func (c *client) gitClean(ctx context.Context, repoPath, mode string, opts BulkCleanOptions) ([]string, error) {
	args := []string{"clean", mode}
	if opts.RemoveDirectories {
		args = append(args, "-d")
	}

	if opts.OnlyIgnored {
		args = append(args, "-X")
	} else if opts.RemoveIgnored {
		args = append(args, "-x")
	}

	for _, pattern := range opts.ExcludePatterns {
		args = append(args, "-e", pattern)
	}

	// Forced English locale for parseable output.
	result, err := c.executor.RunWithEnv(ctx, repoPath, []string{"LC_ALL=C"}, args...)
	if err != nil {
		return nil, err
	}
	if result.ExitCode != 0 {
		return nil, fmt.Errorf("exit code %d: %s", result.ExitCode, result.Stderr)
	}
	return parseCleanOutput(result.Stdout), nil
}

// parseCleanOutput extracts file names from git clean output.
// Lines are formatted as "Would remove X" (dry-run) or "Removing X" (force).
func parseCleanOutput(output string) []string {
	var files []string
	lines := strings.SplitSeq(output, "\n")
	for line := range lines {
		// A name can start or end with a space.
		if after, ok := strings.CutPrefix(line, "Would remove "); ok {
			files = append(files, after)
		} else if after, ok := strings.CutPrefix(line, "Removing "); ok {
			files = append(files, after)
		}
	}
	return files
}
