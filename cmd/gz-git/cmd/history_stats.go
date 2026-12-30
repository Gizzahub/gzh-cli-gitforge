// Copyright (c) 2025 Gizzahub
// SPDX-License-Identifier: MIT

package cmd

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/gizzahub/gzh-cli-gitforge/internal/gitcmd"
	"github.com/gizzahub/gzh-cli-gitforge/pkg/cliutil"
	"github.com/gizzahub/gzh-cli-gitforge/pkg/history"
)

var (
	statsSince  string
	statsUntil  string
	statsBranch string
	statsAuthor string
	statsFormat string
)

// statsCmd represents the history stats command.
var statsCmd = &cobra.Command{
	Use:   "stats",
	Short: "Show commit statistics",
	Long: cliutil.QuickStartHelp(`  # Show overall statistics
  gz-git history stats

  # Statistics for last month
  gz-git history stats --since "1 month ago"

  # Statistics for specific branch
  gz-git history stats --branch feature/new-feature

  # Export as JSON
  gz-git history stats --format json > stats.json`),
	Example: ``,
	RunE:    runHistoryStats,
}

func init() {
	historyCmd.AddCommand(statsCmd)

	statsCmd.Flags().StringVar(&statsSince, "since", "", "start date (e.g., '2024-01-01', '1 month ago')")
	statsCmd.Flags().StringVar(&statsUntil, "until", "", "end date (e.g., '2024-12-31', 'yesterday')")
	statsCmd.Flags().StringVarP(&statsBranch, "branch", "b", "", "specific branch (default: current)")
	statsCmd.Flags().StringVar(&statsAuthor, "author", "", "filter by author")
	bindHistoryOutput(statsCmd, &statsFormat)
}

func runHistoryStats(cmd *cobra.Command, args []string) error {
	ctx := context.Background()

	// Validate format
	if err := validateHistoryFormat(statsFormat); err != nil {
		return err
	}

	repo, err := openCurrentRepo(ctx)
	if err != nil {
		return err
	}

	analyzer := history.NewHistoryAnalyzer(gitcmd.NewExecutor())

	// Parse dates
	sinceTime, err := parseDate(statsSince)
	if err != nil {
		return fmt.Errorf("invalid --since date: %w", err)
	}

	untilTime, err := parseDate(statsUntil)
	if err != nil {
		return fmt.Errorf("invalid --until date: %w", err)
	}

	// Build options
	opts := history.AnalyzeOptions{
		Since:  sinceTime,
		Until:  untilTime,
		Branch: statsBranch,
		Author: statsAuthor,
	}

	if !quiet && !cliutil.IsDocument(statsFormat) {
		fmt.Println("Analyzing commit history...")
	}

	// Analyze
	stats, err := analyzer.Analyze(ctx, repo, opts)
	if err != nil {
		return fmt.Errorf("failed to analyze history: %w", err)
	}

	// Format output
	if cliutil.IsDocument(statsFormat) {
		return cliutil.WriteDocument(cmd.OutOrStdout(), statsFormat, stats)
	}
	format, err := parseOutputFormat(statsFormat)
	if err != nil {
		return err
	}

	formatter := history.NewFormatter(format)
	output, err := formatter.FormatCommitStats(stats)
	if err != nil {
		return fmt.Errorf("failed to format output: %w", err)
	}

	fmt.Println(string(output))
	return nil
}

// parseOutputFormat converts string format to OutputFormat enum.
// It must accept every format that validateHistoryFormat allows.
func parseOutputFormat(format string) (history.OutputFormat, error) {
	switch format {
	case "table", "default", "compact":
		return history.FormatTable, nil
	case "json":
		return history.FormatJSON, nil
	case "csv":
		return history.FormatCSV, nil
	case "markdown", "md":
		return history.FormatMarkdown, nil
	case "llm":
		return history.FormatLLM, nil
	default:
		return history.FormatTable, fmt.Errorf("unknown format: %s (valid: %s)", format, strings.Join(ValidHistoryFormats, ", "))
	}
}

func bindHistoryOutput(cmd *cobra.Command, format *string) {
	cliutil.BindOutput(cmd, format, true, false)
	var export string
	cmd.Flags().StringVar(&export, "export-format", "", "Export as csv or markdown")
	args := cmd.Args
	cmd.Args = func(c *cobra.Command, values []string) error {
		if err := args(c, values); err != nil {
			return err
		}
		if export == "" {
			return nil
		}
		if cliutil.HasOutputSelection(c) || (export != "csv" && export != "markdown") {
			return fmt.Errorf("--export-format requires csv or markdown without output options")
		}
		*format = export
		return nil
	}
}
