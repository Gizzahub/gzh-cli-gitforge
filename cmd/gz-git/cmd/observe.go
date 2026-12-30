// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package cmd

import (
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/gizzahub/gzh-cli-gitforge/pkg/cliutil"
	"github.com/gizzahub/gzh-cli-gitforge/pkg/contextref"
)

func newObserveCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "observe [dir]",
		Short: "Observe tracked context-reference state",
		Long: cliutil.QuickStartHelp(`  # Observe the current repository
  gz-git observe

  # Observe a repository path
  gz-git observe /path/to/repo`) + `

 Exit Codes:
  0  observation succeeded (read JSON for findings)
  1  gz-git transport fault

 This command never exits 2 or 3. It launches no other program and does not
 install, apply, or mutate Git config, the index, worktree files, modes, or
 hooks.`,
		Args: cobra.MaximumNArgs(1),
		RunE: runObserve,
	}
	return cmd
}

func runObserve(cmd *cobra.Command, args []string) error {
	opts := contextref.Options{}
	if len(args) == 1 {
		opts.Dir = args[0]
	}
	obs, err := contextref.Observe(cmdContext(cmd), opts)
	if err != nil {
		return cliutil.NewExitError(cliutil.ExitToolError, err)
	}
	enc := json.NewEncoder(cmd.OutOrStdout())
	enc.SetEscapeHTML(false)
	if err := enc.Encode(obs); err != nil {
		return cliutil.NewExitError(cliutil.ExitToolError, fmt.Errorf("encode observation: %w", err))
	}
	if obs.ExitCode != cliutil.ExitOK {
		return cliutil.NewExitError(obs.ExitCode, fmt.Errorf("observation fault"))
	}
	return nil
}

func init() {
	rootCmd.AddCommand(textOutput(newObserveCommand()))
}
