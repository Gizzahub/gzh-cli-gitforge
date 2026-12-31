// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package cmd

import (
	"github.com/spf13/cobra"

	"github.com/gizzahub/gzh-cli-core/cli"
	"github.com/gizzahub/gzh-cli-gitforge/pkg/cliutil"
)

// Text and fixed-output commands are declared explicitly. Bulk and document
// commands declare their policies where they register their output flags.
func init() {
	cliutil.BindProtocol(forgeBootstrapApplyCmd, new(bool), true)
	for _, command := range []*cobra.Command{
		rootCmd, blockCmd, branchCmd, branchListCmd, branchNameCmd,
		cleanupCmd, cleanupWizardCmd, configCmd, configHierarchyCmd,
		configInitCmd, configShowCmd, configProfileCmd, configProfileListCmd,
		configProfileShowCmd, configProfileCreateCmd, configProfileUseCmd,
		configProfileDeleteCmd, configTokenCmd, configTokenGetCmd,
		configTokenSetCmd, configTokenDeleteCmd, conflictCmd, detectCmd,
		forgeBootstrapCmd, forgeBootstrapPlanCmd,
		handoffCmd, historyCmd, blameCmd, integrateCmd, integrateQueueCmd,
		integrateProvisionCmd, integrateProvisionSiblingsCmd, prCmd,
		prCreateCmd, schemaCmd, stashCmd, tagCmd, tagAutoCmd,
		worktreeCmd, worktreeAddCmd, worktreeRemoveCmd,
	} {
		cli.DeclareTextOutput(command)
	}
}

func textOutput(cmd *cobra.Command) *cobra.Command {
	cli.DeclareTextOutput(cmd)
	return cmd
}

func prepareOutputTree() {
	// Register the custom help command before core initializes Cobra builtins.
	rootCmd.InitDefaultHelpCmd()
	cli.DeclareCobraBuiltins(rootCmd)
}
