// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package cmd

import (
	"os"

	"github.com/spf13/cobra"

	"github.com/gizzahub/gzh-cli-gitforge/internal/gitcmd"
	"github.com/gizzahub/gzh-cli-gitforge/pkg/integrate"
)

func newIntegrateReclaimRefCmd() *cobra.Command {
	var request integrate.PinnedRefReclaim
	cmd := &cobra.Command{
		Use:   "reclaim-ref",
		Short: "Reclaim one landed task ref at a pinned origin",
		Long:  "Verify the remote landing and remove only the exact recorded task ref. The caller supplies authorization. No worktree is modified.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			dir, err := os.Getwd()
			if err != nil {
				return err
			}
			request.RepoPath = dir
			return integrate.ReclaimPinnedRef(cmdContext(cmd), gitcmd.NewExecutor(), request)
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&request.Endpoint, "endpoint", "", "Provisioned origin endpoint")
	flags.StringVar(&request.TaskRef, "task-ref", "", "Exact refs/heads/dev/ task ref")
	flags.StringVar(&request.LandingRef, "landing-ref", "", "Remote branch containing the approved task commit")
	flags.StringVar(&request.Expected, "expected", "", "Expected full task commit ID")
	for _, name := range []string{"endpoint", "task-ref", "landing-ref", "expected"} {
		_ = cmd.MarkFlagRequired(name)
	}
	return cmd
}

func init() {
	integrateCmd.AddCommand(textOutput(newIntegrateReclaimRefCmd()))
}
