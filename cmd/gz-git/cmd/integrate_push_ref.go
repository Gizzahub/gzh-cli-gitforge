// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package cmd

import (
	"os"

	"github.com/spf13/cobra"

	"github.com/gizzahub/gzh-cli-gitforge/internal/gitcmd"
	"github.com/gizzahub/gzh-cli-gitforge/pkg/integrate"
)

func newIntegratePushRefCmd() *cobra.Command {
	var request integrate.PinnedRefPush
	cmd := &cobra.Command{
		Use:   "push-ref",
		Short: "Fast-forward one approved ref at a pinned origin",
		Long:  "Apply one exact fast-forward from a provisioned writer checkout. The caller owns approval and remote result reconciliation. The operation does not check out or reclaim branches or worktrees.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			dir, err := os.Getwd()
			if err != nil {
				return err
			}
			request.RepoPath = dir
			return integrate.PushPinnedRef(cmdContext(cmd), gitcmd.NewExecutor(), request)
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&request.Endpoint, "endpoint", "", "Provisioned, credential-free origin endpoint")
	flags.StringVar(&request.Ref, "ref", "", "Exact refs/heads target")
	flags.StringVar(&request.Before, "before", "", "Expected full old commit ID")
	flags.StringVar(&request.After, "after", "", "Approved full new commit ID")
	for _, name := range []string{"endpoint", "ref", "before", "after"} {
		_ = cmd.MarkFlagRequired(name)
	}
	return cmd
}

func init() {
	integrateCmd.AddCommand(textOutput(newIntegratePushRefCmd()))
}
