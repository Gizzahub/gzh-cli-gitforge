// Copyright (c) 2025 Gizzahub
// SPDX-License-Identifier: MIT

package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/gizzahub/gzh-cli-gitforge/internal/gitcmd"
	"github.com/gizzahub/gzh-cli-gitforge/pkg/cliutil"
	"github.com/gizzahub/gzh-cli-gitforge/pkg/config"
	"github.com/gizzahub/gzh-cli-gitforge/pkg/repository"
)

var (
	switchFlags   BulkCommandFlags
	switchCreate  bool
	switchForce   bool
	switchPrimary bool
	switchFrom    []string
)

// switchCmd represents the switch command.
var switchCmd = &cobra.Command{
	Use:   "switch <branch> [directory] | switch --primary --from <branches> [directory]",
	Short: "Switch branches across multiple repositories",
	Long: cliutil.QuickStartHelp(`  # Switch all repos to develop branch
  gz-git switch develop

  # Create branch if it doesn't exist
  gz-git switch feature/new --create

  # Use custom parallelism
  gz-git switch main -j 10

  # Only include specific repos
  gz-git switch develop --include "gzh-cli-.*"

  # Switch each repo on master or main to the branch it declares
  gz-git switch --primary --from master,main -d 2 ~/projects

  # Force switch (discards uncommitted changes - DANGEROUS!)
  gz-git switch main --force`) + cliutil.ExitCodesBulkHelp(),
	Args: validateSwitchArgs,
	RunE: runSwitch,
}

func init() {
	rootCmd.AddCommand(switchCmd)

	// Common bulk operation flags (except watch/interval which don't apply to switch)
	addBulkFlagsWithOpts(switchCmd, &switchFlags, BulkFlagOptions{SkipWatch: true, SkipFetch: true})

	// Switch-specific flags (no -f shorthand for force to avoid conflict with --format)
	switchCmd.Flags().BoolVarP(&switchCreate, "create", "c", false, "create branch if it doesn't exist")
	switchCmd.Flags().BoolVar(&switchForce, "force", false, "force switch even with uncommitted changes (DANGEROUS!)")
	switchCmd.Flags().BoolVar(&switchPrimary, "primary", false, "switch each repository to the branch.integrationBranch its .gz-git.yaml declares")
	switchCmd.Flags().StringSliceVar(&switchFrom, "from", nil, "current branches --primary may leave, comma-separated (required with --primary)")
	switchCmd.MarkFlagsMutuallyExclusive("primary", "create")
	switchCmd.MarkFlagsMutuallyExclusive("primary", "force")
}

// validateSwitchArgs applies the argument shape of each mode: with --primary the
// repositories name the branch, so the only argument is the directory.
func validateSwitchArgs(cmd *cobra.Command, args []string) error {
	if !switchPrimary {
		if len(switchFrom) > 0 {
			return errors.New("--from requires --primary")
		}
		return cobra.RangeArgs(1, 2)(cmd, args)
	}
	if len(switchFrom) == 0 {
		return errors.New("--primary requires --from with the branches it may leave, for example --from master,main")
	}
	for _, branch := range switchFrom {
		if err := gitcmd.SanitizeBranchName(branch); err != nil {
			return fmt.Errorf("invalid --from branch %q: %w", branch, err)
		}
	}
	return cobra.MaximumNArgs(1)(cmd, args)
}

func runSwitch(cmd *cobra.Command, args []string) error {
	ctx := context.Background()

	// Get branch name (required unless each repository names its own)
	var branch string
	var resolveBranch func(context.Context, string) (string, error)
	if switchPrimary {
		resolveBranch = config.ResolveDeclaredIntegrationBranch
	} else {
		branch, args = args[0], args[1:]
	}

	// Get directory (optional, defaults to current)
	directory := "."
	if len(args) > 0 {
		directory = args[0]
	}

	// Validate directory exists
	if _, err := os.Stat(directory); err != nil {
		return fmt.Errorf("directory does not exist: %s", directory)
	}

	// Validate depth
	if err := resolveBulkDepth(cmd, directory, &switchFlags.Depth); err != nil {
		return err
	}

	// Validate format
	if err := validateBulkFormat(switchFlags.Format); err != nil {
		return err
	}

	// Create client
	client := repository.NewClient()

	// Create logger for verbose mode
	logger := createBulkLogger(verbose)

	// Build options
	repoSelection, err := resolveBulkSelection(directory, &switchFlags)
	if err != nil {
		return err
	}
	opts := repository.BulkSwitchOptions{
		Directory:         directory,
		Branch:            branch,
		ResolveBranch:     resolveBranch,
		FromBranches:      switchFrom,
		Parallel:          switchFlags.Parallel,
		MaxDepth:          switchFlags.Depth,
		DryRun:            switchFlags.DryRun,
		Verbose:           verbose,
		Create:            switchCreate,
		Force:             switchForce,
		IncludeSubmodules: switchFlags.IncludeSubmodules,
		IncludePattern:    switchFlags.Include,
		ExcludePattern:    resolveScanExclude(directory, switchFlags.Exclude),
		Selection:         repoSelection,
		Logger:            logger,
		ProgressCallback:  createProgressCallback("Switching", switchFlags.Format, quiet),
	}

	// Print header
	printScanningMessage(switchFlags.Format, quiet, directory, switchFlags.Depth, switchFlags.Parallel, switchFlags.DryRun)

	// Execute bulk switch
	result, err := client.BulkSwitch(ctx, opts)
	if err != nil {
		return fmt.Errorf("bulk switch failed: %w", err)
	}

	// Display results (--quiet only drops human output)
	var outputErr error
	if shouldShowResults(switchFlags.Format, quiet) {
		outputErr = displaySwitchResults(result, switchFlags.Format)
	}

	// Signal partial failure via exit code 2
	return errors.Join(outputErr, errPartialFailure(result.Summary[repository.StatusError], result.TotalProcessed))
}

// displaySwitchResults displays the results of a bulk switch operation.
func displaySwitchResults(result *repository.BulkSwitchResult, format string) error {
	// JSON or LLM output mode
	if cliutil.IsMachineFormat(format) {
		return displaySwitchResultsStructured(result, format)
	}

	// Compact mode: unchanged
	if format == "compact" {
		fmt.Println()
		fmt.Printf("Target branch: %s\n", switchTargetLabel(result))
		fmt.Printf("Scanned: %d repositories\n", result.TotalScanned)
		fmt.Printf("Processed: %d repositories\n", result.TotalProcessed)
		fmt.Println()
		for _, repo := range result.Repositories {
			if repo.Status != repository.StatusSwitched &&
				repo.Status != repository.StatusAlreadyOnBranch &&
				repo.Status != repository.StatusBranchCreated {
				displaySwitchRepoResult(repo)
			}
		}
		fmt.Println()
		displaySwitchSummary(result)
		fmt.Printf("Duration: %s\n", result.Duration.Round(time.Millisecond))
		return nil
	}

	fmt.Println()

	if verbose {
		// Verbose: full detailed output (old default behavior)
		fmt.Printf("Target branch: %s\n", switchTargetLabel(result))
		fmt.Printf("Scanned: %d repositories\n", result.TotalScanned)
		fmt.Printf("Processed: %d repositories\n", result.TotalProcessed)
		fmt.Println()
		for _, repo := range result.Repositories {
			displaySwitchRepoResult(repo)
		}
		fmt.Println()
		displaySwitchSummary(result)
		fmt.Printf("Duration: %s\n", result.Duration.Round(time.Millisecond))
	} else {
		// Default: one-line summary + failures only
		type switchIcon struct {
			icon  string
			label string
		}
		switchIcons := map[string]switchIcon{
			repository.StatusSwitched:            {"+", "switched"},
			repository.StatusBranchCreated:       {"+", "created"},
			repository.StatusAlreadyOnBranch:     {"=", "already"},
			repository.StatusWouldSwitch:         {"~", "would-switch"},
			repository.StatusDirty:               {"!", "dirty"},
			repository.StatusRebaseInProgress:    {"!", "rebasing"},
			repository.StatusMergeInProgress:     {"!", "merging"},
			repository.StatusBranchNotFound:      {"?", "not-found"},
			repository.StatusOperationInProgress: {"!", "unfinished"},
			repository.StatusBranchInUse:         {"!", "in-use"},
			repository.StatusOtherBranch:         {"-", "other-branch"},
			repository.StatusLinkedWorktree:      {"-", "linked-worktree"},
			repository.StatusNoDeclaredBranch:    {"-", "undeclared"},
			repository.StatusError:               {"✗", "error"},
		}
		switchOrder := []string{
			repository.StatusSwitched, repository.StatusBranchCreated,
			repository.StatusAlreadyOnBranch, repository.StatusWouldSwitch,
			repository.StatusDirty, repository.StatusRebaseInProgress, repository.StatusMergeInProgress,
			repository.StatusOperationInProgress, repository.StatusBranchNotFound, repository.StatusBranchInUse,
			repository.StatusOtherBranch, repository.StatusLinkedWorktree, repository.StatusNoDeclaredBranch,
			repository.StatusError,
		}

		var parts []string
		for _, key := range switchOrder {
			count, ok := result.Summary[key]
			if !ok || count == 0 {
				continue
			}
			info := switchIcons[key]
			parts = append(parts, fmt.Sprintf("%s%d %s", info.icon, count, info.label))
		}
		bracket := ""
		if len(parts) > 0 {
			bracket = "  [" + strings.Join(parts, "  ") + "]"
		}
		durationStr := result.Duration.Round(time.Millisecond).String()
		fmt.Printf("Switched → %s: %d repos%s  %s\n", switchTargetLabel(result), result.TotalProcessed, bracket, durationStr)

		// Show failures and skipped repos only. When each repository names its own
		// target, the header cannot say what moved, so show those rows too.
		for _, repo := range result.Repositories {
			switch repo.Status {
			case repository.StatusError, repository.StatusDirty,
				repository.StatusRebaseInProgress, repository.StatusMergeInProgress,
				repository.StatusOperationInProgress, repository.StatusBranchNotFound,
				repository.StatusBranchInUse, repository.StatusOtherBranch:
				displaySwitchRepoResult(repo)
			case repository.StatusSwitched, repository.StatusWouldSwitch:
				if result.TargetBranch == "" {
					displaySwitchRepoResult(repo)
				}
			}
		}
	}
	return nil
}

// switchTargetLabel names the target in human output.
func switchTargetLabel(result *repository.BulkSwitchResult) string {
	if result.TargetBranch == "" {
		return "declared branch"
	}
	return result.TargetBranch
}

// displaySwitchRepoResult displays a single repository switch result.
func displaySwitchRepoResult(repo repository.RepositorySwitchResult) {
	var icon string
	switch repo.Status {
	case repository.StatusSwitched:
		icon = "+"
	case repository.StatusBranchCreated:
		icon = "+"
	case repository.StatusAlreadyOnBranch:
		icon = "="
	case repository.StatusWouldSwitch:
		icon = "~"
	case repository.StatusDirty:
		icon = "!"
	case repository.StatusBranchNotFound:
		icon = "?"
	case repository.StatusRebaseInProgress, repository.StatusMergeInProgress,
		repository.StatusOperationInProgress, repository.StatusBranchInUse:
		icon = "!"
	case repository.StatusOtherBranch, repository.StatusLinkedWorktree, repository.StatusNoDeclaredBranch:
		icon = "-"
	default:
		icon = "x"
	}

	fmt.Printf("[%s] %-40s %s\n", icon, repo.RelativePath, repo.Message)
}

// displaySwitchSummary displays the summary of bulk switch results.
func displaySwitchSummary(result *repository.BulkSwitchResult) {
	fmt.Print("Summary: ")

	parts := []string{}

	if count := result.Summary[repository.StatusSwitched]; count > 0 {
		parts = append(parts, fmt.Sprintf("%d switched", count))
	}
	if count := result.Summary[repository.StatusBranchCreated]; count > 0 {
		parts = append(parts, fmt.Sprintf("%d created", count))
	}
	if count := result.Summary[repository.StatusAlreadyOnBranch]; count > 0 {
		parts = append(parts, fmt.Sprintf("%d already", count))
	}
	if count := result.Summary[repository.StatusWouldSwitch]; count > 0 {
		parts = append(parts, fmt.Sprintf("%d would-switch", count))
	}
	if count := result.Summary[repository.StatusDirty]; count > 0 {
		parts = append(parts, fmt.Sprintf("%d dirty", count))
	}
	if count := result.Summary[repository.StatusBranchNotFound]; count > 0 {
		parts = append(parts, fmt.Sprintf("%d not-found", count))
	}
	if count := result.Summary[repository.StatusRebaseInProgress]; count > 0 {
		parts = append(parts, fmt.Sprintf("%d rebasing", count))
	}
	if count := result.Summary[repository.StatusMergeInProgress]; count > 0 {
		parts = append(parts, fmt.Sprintf("%d merging", count))
	}
	if count := result.Summary[repository.StatusOperationInProgress]; count > 0 {
		parts = append(parts, fmt.Sprintf("%d unfinished", count))
	}
	if count := result.Summary[repository.StatusBranchInUse]; count > 0 {
		parts = append(parts, fmt.Sprintf("%d in-use", count))
	}
	if count := result.Summary[repository.StatusOtherBranch]; count > 0 {
		parts = append(parts, fmt.Sprintf("%d other-branch", count))
	}
	if count := result.Summary[repository.StatusLinkedWorktree]; count > 0 {
		parts = append(parts, fmt.Sprintf("%d linked-worktree", count))
	}
	if count := result.Summary[repository.StatusNoDeclaredBranch]; count > 0 {
		parts = append(parts, fmt.Sprintf("%d undeclared", count))
	}
	if count := result.Summary[repository.StatusError]; count > 0 {
		parts = append(parts, fmt.Sprintf("%d errors", count))
	}

	if len(parts) == 0 {
		fmt.Println("no changes")
	} else {
		for i, part := range parts {
			if i > 0 {
				fmt.Print(", ")
			}
			fmt.Print(part)
		}
		fmt.Println()
	}
}

// SwitchJSONOutput represents the JSON output structure for switch command.
type SwitchJSONOutput struct {
	TargetBranch   string                       `json:"target_branch"`
	TotalScanned   int                          `json:"total_scanned"`
	TotalProcessed int                          `json:"total_processed"`
	DurationMs     int64                        `json:"duration_ms"`
	Summary        map[string]int               `json:"summary"`
	Repositories   []SwitchRepositoryJSONOutput `json:"repositories"`
}

// SwitchRepositoryJSONOutput represents a single repository in JSON output.
type SwitchRepositoryJSONOutput struct {
	Path           string `json:"path"`
	Status         string `json:"status"`
	PreviousBranch string `json:"previous_branch,omitempty"`
	CurrentBranch  string `json:"current_branch,omitempty"`
	TargetBranch   string `json:"target_branch,omitempty"`
	Message        string `json:"message,omitempty"`
	DurationMs     int64  `json:"duration_ms,omitempty"`
}

func displaySwitchResultsStructured(result *repository.BulkSwitchResult, format string) error {
	// Convert summary keys to strings
	summary := make(map[string]int)
	for k, v := range result.Summary {
		summary[k] = v
	}

	output := SwitchJSONOutput{
		TargetBranch:   result.TargetBranch,
		TotalScanned:   result.TotalScanned,
		TotalProcessed: result.TotalProcessed,
		DurationMs:     result.Duration.Milliseconds(),
		Summary:        summary,
		Repositories:   make([]SwitchRepositoryJSONOutput, 0, len(result.Repositories)),
	}

	for _, repo := range result.Repositories {
		repoOutput := SwitchRepositoryJSONOutput{
			Path:           repo.RelativePath,
			Status:         repo.Status,
			PreviousBranch: repo.PreviousBranch,
			CurrentBranch:  repo.CurrentBranch,
			TargetBranch:   repo.TargetBranch,
			Message:        repo.Message,
			DurationMs:     repo.Duration.Milliseconds(),
		}
		output.Repositories = append(output.Repositories, repoOutput)
	}

	return writeBulkOutput(format, output)
}
