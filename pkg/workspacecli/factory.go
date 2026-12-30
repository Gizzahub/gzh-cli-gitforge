// Copyright (c) 2025 Gizzahub
// SPDX-License-Identifier: MIT

package workspacecli

import (
	"github.com/spf13/cobra"

	"github.com/gizzahub/gzh-cli-core/cli"
)

// DefaultConfigFile is the default workspace config filename.
const DefaultConfigFile = ".gz-git.yaml"

// CommandFactory builds workspace CLI commands.
type CommandFactory struct{}

// NewRootCmd returns the workspace root command.
func (f CommandFactory) NewRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:   "workspace",
		Short: "Manage local workspace with config-based repository sync",
		Long: `Manage local workspace with config-based repository synchronization.

Workspace commands handle local config file operations for managing
multiple git repositories as a workspace.

Config File:
  Default: .gz-git.yaml (in current directory)
  Custom:  Use -c/--config flag to specify different file

Examples:
  # Initialize workspace (scan and create config)
  gz-git workspace init .
  gz-git workspace init ~/mydevbox

  # Sync repositories
  gz-git workspace sync

  # Check workspace status
  gz-git workspace status

  # Use custom config file
  gz-git workspace sync -c myworkspace.yaml`,
		// Runnable help keeps NoArgs effective: a bare parent still prints this
		// help, and an unknown or retired subcommand is refused with an
		// explicit unknown-command error (exit 1) instead of being swallowed
		// as help.
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
	}

	// Define Groups
	// Define Groups
	// ANSI color codes
	const (
		colorCyanBold   = "\033[1;36m"
		colorYellowBold = "\033[1;33m"
		colorReset      = "\033[0m"
	)

	mgmtGroup := &cobra.Group{ID: "mgmt", Title: colorYellowBold + "Management" + colorReset}
	opsGroup := &cobra.Group{ID: "ops", Title: colorYellowBold + "Operations" + colorReset}
	diagGroup := &cobra.Group{ID: "diag", Title: colorYellowBold + "Diagnostics" + colorReset}

	root.AddGroup(mgmtGroup, opsGroup, diagGroup)

	// Management
	initCmd := f.newInitCmd()
	initCmd.GroupID = mgmtGroup.ID
	cli.DeclareTextOutput(initCmd)
	root.AddCommand(initCmd)

	addCmd := f.newAddCmd()
	addCmd.GroupID = mgmtGroup.ID
	cli.DeclareTextOutput(addCmd)
	root.AddCommand(addCmd)

	generateCmd := f.newGenerateCmd()
	generateCmd.GroupID = mgmtGroup.ID
	cli.DeclareTextOutput(generateCmd)
	root.AddCommand(generateCmd)

	// Operations
	syncCmd := f.newSyncCmd()
	syncCmd.GroupID = opsGroup.ID
	root.AddCommand(syncCmd)

	// Diagnostics
	statusCmd := f.newStatusCmd()
	statusCmd.GroupID = diagGroup.ID
	root.AddCommand(statusCmd)

	validateCmd := f.newValidateCmd()
	validateCmd.GroupID = diagGroup.ID
	cli.DeclareTextOutput(validateCmd)
	root.AddCommand(validateCmd)

	listCmd := f.newListCmd()
	listCmd.GroupID = diagGroup.ID
	root.AddCommand(listCmd)

	cli.DeclareTextOutput(root)
	return root
}
