// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package cmd

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/gizzahub/gzh-cli-gitforge/pkg/cliutil"
	"github.com/gizzahub/gzh-cli-gitforge/pkg/repository"
	"github.com/gizzahub/gzh-cli-gitforge/pkg/tag"
)

var (
	tagMessage         string
	tagForce           bool
	tagPushAll         bool
	tagBump            string
	tagCreateBulkFlags BulkCommandFlags
	tagAutoBulkFlags   BulkCommandFlags
	tagListBulkFlags   BulkCommandFlags
	tagPushBulkFlags   BulkCommandFlags
	tagStatusBulkFlags BulkCommandFlags
)

// tagCmd represents the tag command group.
var tagCmd = &cobra.Command{
	Use:   "tag",
	Short: "Tag management commands",
	Long: cliutil.QuickStartHelp(`  # Create a tag
  gz-git tag create v1.0.0 -m "Release 1.0.0"

  # Auto-bump version (patch: v1.0.0 -> v1.0.1)
  gz-git tag auto --bump=patch

  # List tags
  gz-git tag list

  # Push tags
  gz-git tag push --all

  # BULK: Create same tag across all repos
  gz-git tag create v1.0.0 . -m "Release"

  # BULK: Check tag status
  gz-git tag status .`) + cliutil.ExitCodesBulkHelp(),
	Example: ``,
	Args:    cobra.NoArgs,
	// Runnable help keeps NoArgs effective: a bare parent still prints this
	// help, and an unknown or retired subcommand is refused with an explicit
	// unknown-command error (exit 1) instead of being swallowed as help.
	RunE: func(cmd *cobra.Command, args []string) error {
		return cmd.Help()
	},
}

// tagCreateCmd creates a tag.
var tagCreateCmd = &cobra.Command{
	Use:   "create <name> [directory]",
	Short: "Create a tag",
	Long: cliutil.QuickStartHelp(`  # Create annotated tag
  gz-git tag create v1.0.0 -m "Release 1.0.0"

  # Force overwrite existing tag
  gz-git tag create v1.0.0 -f

  # BULK: Create tag in all repos
  gz-git tag create v1.0.0 . -m "Release"`),
	Example: ``,
	Args:    cobra.RangeArgs(1, 2),
	RunE:    runTagCreate,
}

// tagAutoCmd auto-generates next version.
var tagAutoCmd = &cobra.Command{
	Use:   "auto [directory]",
	Short: "Auto-generate next version tag",
	Long: cliutil.QuickStartHelp(`  # Bump patch version (v1.0.0 -> v1.0.1)
  gz-git tag auto --bump=patch

  # Bump minor version (v1.0.0 -> v1.1.0)
  gz-git tag auto --bump=minor

  # Bump major version (v1.0.0 -> v2.0.0)
  gz-git tag auto --bump=major

  # Tag the repository in another directory (one repository, not a scan)
  gz-git tag auto ~/projects/app`),
	Example: ``,
	Args:    cobra.MaximumNArgs(1),
	RunE:    runTagAuto,
}

// tagListCmd lists tags.
var tagListCmd = &cobra.Command{
	Use:   "list [directory]",
	Short: "List tags",
	Long: cliutil.QuickStartHelp(`  # List tags
  gz-git tag list

  # BULK: List tags across all repos
  gz-git tag list .`),
	Example: ``,
	RunE:    runTagList,
}

// tagPushCmd pushes tags.
var tagPushCmd = &cobra.Command{
	Use:   "push [name] [directory]",
	Short: "Push tags to remote",
	Long: cliutil.QuickStartHelp(`  # Push a single tag (current repo)
  gz-git tag push v1.2.3

  # Push all tags (current repo)
  gz-git tag push --all

  # BULK: Push a single tag from every repo under a directory
  gz-git tag push v1.2.3 .

  # BULK: Push all tags from every repo under a directory
  gz-git tag push --all .`),
	Example: ``,
	Args:    cobra.MaximumNArgs(2),
	RunE:    runTagPush,
}

// tagStatusCmd shows tag status.
var tagStatusCmd = &cobra.Command{
	Use:   "status [directory]",
	Short: "Show tag status",
	Long:  `Show tag status across repositories.`,
	RunE:  runTagStatus,
}

func init() {
	rootCmd.AddCommand(tagCmd)
	tagCmd.AddCommand(tagCreateCmd)
	tagCmd.AddCommand(tagAutoCmd)
	tagCmd.AddCommand(tagListCmd)
	tagCmd.AddCommand(tagPushCmd)
	tagCmd.AddCommand(tagStatusCmd)

	// Create flags
	tagCreateCmd.Flags().StringVarP(&tagMessage, "message", "m", "", "tag message (creates annotated tag)")
	tagCreateCmd.Flags().BoolVarP(&tagForce, "force", "f", false, "force overwrite existing tag")

	// Auto flags
	tagAutoCmd.Flags().StringVar(&tagBump, "bump", "patch", "version bump type: major, minor, patch")
	tagAutoCmd.Flags().StringVarP(&tagMessage, "message", "m", "", "tag message")
	tagAutoCmd.Flags().BoolVarP(&tagAutoBulkFlags.DryRun, "dry-run", "n", false, "show what would be done without doing it")

	// Push flags
	tagPushCmd.Flags().BoolVar(&tagPushAll, "all", false, "push all tags instead of a named one")

	// Bulk flags for subcommands (using shared addBulkFlags)
	addBulkFlags(tagCreateCmd, &tagCreateBulkFlags)
	addBulkFlags(tagListCmd, &tagListBulkFlags)
	addBulkFlags(tagPushCmd, &tagPushBulkFlags)
	addBulkFlags(tagStatusCmd, &tagStatusBulkFlags)
}

func runTagCreate(cmd *cobra.Command, args []string) error {
	ctx := context.Background()
	tagName := args[0]
	if err := validateBulkFormat(tagCreateBulkFlags.Format); err != nil {
		return err
	}

	// Bulk mode
	if len(args) > 1 {
		// A mistyped directory would otherwise scan nothing and exit 0.
		if _, err := validateBulkDirectory(args[1:]); err != nil {
			return err
		}
		if err := resolveBulkDepth(cmd, args[1], &tagCreateBulkFlags.Depth); err != nil {
			return err
		}
		return runBulkTagCreate(ctx, args[1], tagName)
	}

	// Single repo mode
	return runSingleTagCreate(ctx, tagName)
}

func runSingleTagCreate(ctx context.Context, tagName string) error {
	repo, err := openCurrentRepo(ctx)
	if err != nil {
		return err
	}

	mgr := tag.NewManager()
	opts := tag.CreateOptions{
		Name:    tagName,
		Message: tagMessage,
		Force:   tagForce,
		DryRun:  tagCreateBulkFlags.DryRun,
	}

	if err := mgr.Create(ctx, repo, opts); err != nil {
		return fmt.Errorf("failed to create tag: %w", err)
	}

	status, message := repository.StatusTagCreated, "Created tag "+tagName
	if opts.DryRun {
		status, message = repository.StatusWouldCreateTag, "Would create tag "+tagName
	}
	return printSingleTagResult(ctx, mgr, repo, "create", status, message, tagCreateBulkFlags.Format)
}

// printSingleTagResult reports a tag operation on the current repository. A
// machine format gets the same document as a directory with one repository.
func printSingleTagResult(ctx context.Context, mgr tag.Manager, repo *repository.Repository, operation, status, message, format string) error {
	if cliutil.IsMachineFormat(format) {
		tags, err := mgr.List(ctx, repo, tag.ListOptions{})
		if err != nil {
			return err
		}
		return displayTagResultsStructured(&repository.BulkTagResult{
			TotalScanned:   1,
			TotalProcessed: 1,
			TotalTagCount:  len(tags),
			Repositories: []repository.RepositoryTagResult{{
				Path:         repo.Path,
				RelativePath: filepath.Base(repo.Path),
				Status:       status,
				Message:      message,
			}},
		}, operation, format)
	}

	switch status {
	case repository.StatusWouldCreateTag, repository.StatusWouldPushTag:
		// The preview is the result that was asked for, so --quiet keeps it.
		fmt.Println(message)
	case repository.StatusNoTags:
		if !quiet {
			fmt.Println(message)
		}
	default:
		if !quiet {
			fmt.Printf("✓ %s\n", message)
		}
	}
	return nil
}

func runBulkTagCreate(ctx context.Context, directory, tagName string) error {
	client := repository.NewClient()

	repoSelection, err := resolveBulkSelection(directory, &tagCreateBulkFlags)
	if err != nil {
		return err
	}
	opts := repository.BulkTagOptions{
		Directory:      directory,
		Parallel:       tagCreateBulkFlags.Parallel,
		MaxDepth:       tagCreateBulkFlags.Depth,
		DryRun:         tagCreateBulkFlags.DryRun,
		Operation:      "create",
		TagName:        tagName,
		Message:        tagMessage,
		Force:          tagForce,
		IncludePattern: tagCreateBulkFlags.Include,
		ExcludePattern: resolveScanExclude(directory, tagCreateBulkFlags.Exclude),
		Selection:      repoSelection,
		Logger:         repository.NewNoopLogger(),
	}

	printScanningMessage(tagCreateBulkFlags.Format, quiet, directory, tagCreateBulkFlags.Depth, tagCreateBulkFlags.Parallel, tagCreateBulkFlags.DryRun)

	result, err := client.BulkTag(ctx, opts)
	if err != nil {
		return fmt.Errorf("bulk tag create failed: %w", err)
	}

	outputErr := printBulkTagResult(result, "create", tagCreateBulkFlags.DryRun, tagCreateBulkFlags.Format)
	return errors.Join(outputErr, errPartialFailure(result.Summary[repository.StatusError], result.TotalProcessed))
}

func runTagAuto(cmd *cobra.Command, args []string) error {
	ctx := context.Background()

	directory, err := validateBulkDirectory(args)
	if err != nil {
		return err
	}
	repo, err := openRepoAt(ctx, directory)
	if err != nil {
		return err
	}

	mgr := tag.NewManager()

	// Get next version
	nextVersion, err := mgr.NextVersion(ctx, repo, tagBump)
	if err != nil {
		return fmt.Errorf("failed to determine next version: %w", err)
	}

	if tagAutoBulkFlags.DryRun {
		fmt.Printf("Would create tag: %s\n", nextVersion)
		return nil
	}

	// Create tag
	opts := tag.CreateOptions{
		Name:    nextVersion,
		Message: tagMessage,
	}
	if opts.Message == "" {
		opts.Message = fmt.Sprintf("Release %s", nextVersion)
	}

	if err := mgr.Create(ctx, repo, opts); err != nil {
		return fmt.Errorf("failed to create tag: %w", err)
	}

	if !quiet {
		fmt.Printf("✓ Created tag %s\n", nextVersion)
	}

	return nil
}

func runTagList(cmd *cobra.Command, args []string) error {
	directory, err := validateBulkDirectory(args)
	if err != nil {
		return err
	}
	if err := resolveBulkDepth(cmd, directory, &tagListBulkFlags.Depth); err != nil {
		return err
	}
	if err := validateBulkFormat(tagListBulkFlags.Format); err != nil {
		return err
	}
	return runBulkTagList(cmdContext(cmd), directory)
}

func runBulkTagList(ctx context.Context, directory string) error {
	client := repository.NewClient()

	repoSelection, err := resolveBulkSelection(directory, &tagListBulkFlags)
	if err != nil {
		return err
	}
	opts := repository.BulkTagOptions{
		Directory:      directory,
		Parallel:       tagListBulkFlags.Parallel,
		MaxDepth:       tagListBulkFlags.Depth,
		Operation:      "list",
		IncludePattern: tagListBulkFlags.Include,
		ExcludePattern: resolveScanExclude(directory, tagListBulkFlags.Exclude),
		Selection:      repoSelection,
		Logger:         repository.NewNoopLogger(),
	}

	printScanningMessage(tagListBulkFlags.Format, quiet, directory, tagListBulkFlags.Depth, tagListBulkFlags.Parallel, false)

	result, err := client.BulkTag(ctx, opts)
	if err != nil {
		return fmt.Errorf("bulk tag list failed: %w", err)
	}

	outputErr := printBulkTagResult(result, "list", false, tagListBulkFlags.Format)
	return errors.Join(outputErr, errPartialFailure(result.Summary[repository.StatusError], result.TotalProcessed))
}

func runTagPush(cmd *cobra.Command, args []string) error {
	ctx := context.Background()
	if err := validateBulkFormat(tagPushBulkFlags.Format); err != nil {
		return err
	}

	if tagPushAll {
		// All-tags mode. An optional directory arg selects bulk mode.
		if len(args) > 1 {
			return fmt.Errorf("--all pushes every tag and takes only a directory; got %q", args)
		}
		if len(args) > 0 {
			if err := resolveBulkDepth(cmd, args[0], &tagPushBulkFlags.Depth); err != nil {
				return err
			}
			return runBulkTagPush(ctx, args[0], "")
		}
		return runSingleTagPush(ctx, "")
	}

	// Without --all, a tag name is required. A directory after it selects bulk
	// mode, as in tag create. An empty name, such as an unset shell variable, is
	// a missing name.
	if len(args) == 0 || args[0] == "" {
		return fmt.Errorf("either --all or a tag name is required (e.g. 'gz-git tag push v1.2.3' or 'gz-git tag push --all')")
	}
	if len(args) > 1 {
		if err := resolveBulkDepth(cmd, args[1], &tagPushBulkFlags.Depth); err != nil {
			return err
		}
		return runBulkTagPush(ctx, args[1], args[0])
	}
	return runSingleTagPush(ctx, args[0])
}

func runSingleTagPush(ctx context.Context, name string) error {
	repo, err := openCurrentRepo(ctx)
	if err != nil {
		return err
	}

	mgr := tag.NewManager()
	opts := tag.PushOptions{
		All:    tagPushAll,
		Name:   name,
		DryRun: tagPushBulkFlags.DryRun,
	}

	pushed, planned := "Pushed tag "+name, "Would push tag "+name
	if opts.All {
		tags, err := mgr.List(ctx, repo, tag.ListOptions{})
		if err != nil {
			return err
		}
		if len(tags) == 0 {
			return printSingleTagResult(ctx, mgr, repo, "push", repository.StatusNoTags, "No tags to push", tagPushBulkFlags.Format)
		}
		pushed, planned = "Tags pushed", fmt.Sprintf("Would push %d tag(s)", len(tags))
	}

	if err := mgr.Push(ctx, repo, opts); err != nil {
		return fmt.Errorf("failed to push tags: %w", err)
	}

	status, message := repository.StatusTagPushed, pushed
	if opts.DryRun {
		status, message = repository.StatusWouldPushTag, planned
	}
	return printSingleTagResult(ctx, mgr, repo, "push", status, message, tagPushBulkFlags.Format)
}

// runBulkTagPush pushes tagName, or every tag with --all, from each repository
// under directory.
func runBulkTagPush(ctx context.Context, directory, tagName string) error {
	// A mistyped directory would otherwise scan nothing and exit 0.
	if _, err := validateBulkDirectory([]string{directory}); err != nil {
		return err
	}

	client := repository.NewClient()

	repoSelection, err := resolveBulkSelection(directory, &tagPushBulkFlags)
	if err != nil {
		return err
	}
	opts := repository.BulkTagOptions{
		Directory:      directory,
		Parallel:       tagPushBulkFlags.Parallel,
		MaxDepth:       tagPushBulkFlags.Depth,
		DryRun:         tagPushBulkFlags.DryRun,
		Operation:      "push",
		TagName:        tagName,
		PushAll:        tagPushAll,
		IncludePattern: tagPushBulkFlags.Include,
		ExcludePattern: resolveScanExclude(directory, tagPushBulkFlags.Exclude),
		Selection:      repoSelection,
		Logger:         repository.NewNoopLogger(),
	}

	printScanningMessage(tagPushBulkFlags.Format, quiet, directory, tagPushBulkFlags.Depth, tagPushBulkFlags.Parallel, tagPushBulkFlags.DryRun)

	result, err := client.BulkTag(ctx, opts)
	if err != nil {
		return fmt.Errorf("bulk tag push failed: %w", err)
	}

	outputErr := printBulkTagResult(result, "push", tagPushBulkFlags.DryRun, tagPushBulkFlags.Format)
	return errors.Join(outputErr, errPartialFailure(result.Summary[repository.StatusError], result.TotalProcessed))
}

func runTagStatus(cmd *cobra.Command, args []string) error {
	directory, err := validateBulkDirectory(args)
	if err != nil {
		return err
	}
	if err := resolveBulkDepth(cmd, directory, &tagStatusBulkFlags.Depth); err != nil {
		return err
	}
	if err := validateBulkFormat(tagStatusBulkFlags.Format); err != nil {
		return err
	}

	client := repository.NewClient()

	repoSelection, err := resolveBulkSelection(directory, &tagStatusBulkFlags)
	if err != nil {
		return err
	}
	opts := repository.BulkTagOptions{
		Directory:      directory,
		Parallel:       tagStatusBulkFlags.Parallel,
		MaxDepth:       tagStatusBulkFlags.Depth,
		Operation:      "status",
		IncludePattern: tagStatusBulkFlags.Include,
		ExcludePattern: resolveScanExclude(directory, tagStatusBulkFlags.Exclude),
		Selection:      repoSelection,
		Logger:         repository.NewNoopLogger(),
	}

	printScanningMessage(tagStatusBulkFlags.Format, quiet, directory, tagStatusBulkFlags.Depth, tagStatusBulkFlags.Parallel, false)

	result, err := client.BulkTag(cmdContext(cmd), opts)
	if err != nil {
		return fmt.Errorf("tag status failed: %w", err)
	}

	outputErr := printBulkTagResult(result, "status", false, tagStatusBulkFlags.Format)
	return errors.Join(outputErr, errPartialFailure(result.Summary[repository.StatusError], result.TotalProcessed))
}

func printBulkTagResult(result *repository.BulkTagResult, operation string, dryRun bool, format string) error {
	// JSON or LLM output mode
	if format == "json" || format == "llm" {
		return displayTagResultsStructured(result, operation, format)
	}

	modeStr := ""
	if dryRun {
		modeStr = "[DRY-RUN] "
	}

	fmt.Printf("\n%sBulk Tag %s Report\n", modeStr, titleCase(operation))
	fmt.Println(strings.Repeat("─", 50))

	// Show repos with tags
	for _, repo := range result.Repositories {
		switch repo.Status {
		case repository.StatusTagCreated, repository.StatusWouldCreateTag:
			icon := "✓"
			if dryRun {
				icon = "→"
			}
			fmt.Printf("%s %s: %s\n", icon, repo.RelativePath, repo.Message)

		case repository.StatusTagPushed, repository.StatusWouldPushTag:
			icon := "✓"
			if dryRun {
				icon = "→"
			}
			fmt.Printf("%s %s: %s\n", icon, repo.RelativePath, repo.Message)

		case repository.StatusHasTags:
			fmt.Printf("🏷  %s: %s\n", repo.RelativePath, repo.Message)

		case repository.StatusTagExists:
			fmt.Printf("= %s: %s\n", repo.RelativePath, repo.Message)

		case repository.StatusNoTags:
			if verbose {
				fmt.Printf("  %s: %s\n", repo.RelativePath, repo.Message)
			}

		case repository.StatusError:
			fmt.Printf("✗ %s: %s\n", repo.RelativePath, repo.Message)
		}
	}

	fmt.Println(strings.Repeat("─", 50))
	fmt.Printf("Repositories: %d scanned, %d processed\n", result.TotalScanned, result.TotalProcessed)
	fmt.Printf("Total tags: %d\n", result.TotalTagCount)
	fmt.Printf("Duration: %s\n", result.Duration.Round(time.Millisecond))
	return nil
}

// TagJSONOutput represents the JSON output structure for tag command.
type TagJSONOutput struct {
	Operation      string                    `json:"operation"`
	TotalScanned   int                       `json:"total_scanned"`
	TotalProcessed int                       `json:"total_processed"`
	TotalTags      int                       `json:"total_tags"`
	DurationMs     int64                     `json:"duration_ms"`
	Repositories   []TagRepositoryJSONOutput `json:"repositories"`
}

// TagRepositoryJSONOutput represents a single repository in JSON output.
type TagRepositoryJSONOutput struct {
	Path    string `json:"path"`
	Status  string `json:"status"`
	Message string `json:"message,omitempty"`
}

func displayTagResultsStructured(result *repository.BulkTagResult, operation, format string) error {
	output := TagJSONOutput{
		Operation:      operation,
		TotalScanned:   result.TotalScanned,
		TotalProcessed: result.TotalProcessed,
		TotalTags:      result.TotalTagCount,
		DurationMs:     result.Duration.Milliseconds(),
		Repositories:   make([]TagRepositoryJSONOutput, 0, len(result.Repositories)),
	}

	for _, repo := range result.Repositories {
		output.Repositories = append(output.Repositories, TagRepositoryJSONOutput{
			Path:    repo.RelativePath,
			Status:  repo.Status,
			Message: repo.Message,
		})
	}

	return writeBulkOutput(format, output)
}
