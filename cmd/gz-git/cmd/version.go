// Copyright (c) 2025 Gizzahub
// SPDX-License-Identifier: MIT

package cmd

import (
	"fmt"

	"github.com/spf13/cobra"

	gzhcligitforge "github.com/gizzahub/gzh-cli-gitforge"
	"github.com/gizzahub/gzh-cli-gitforge/pkg/cliutil"
)

var versionFormat string

// versionCmd represents the version command.
var versionCmd = &cobra.Command{
	Use:   "version",
	Short: "Show version information",
	Long: cliutil.QuickStartHelp(`  # Show full version info
  gz-git version

  # Show short version number
  gz-git version --short`),
	RunE: func(cmd *cobra.Command, args []string) error {
		short, _ := cmd.Flags().GetBool("short")

		if short && !cliutil.HasOutputSelection(cmd) {
			versionFormat = "default"
		}
		if cliutil.IsDocument(versionFormat) {
			if short {
				return fmt.Errorf("--short requires text output")
			}
			return cliutil.WriteDocument(cmd.OutOrStdout(), versionFormat, gzhcligitforge.VersionInfo())
		}
		if short {
			fmt.Println(gzhcligitforge.ShortVersion())
			return nil
		}

		fmt.Println(gzhcligitforge.VersionString())
		fmt.Printf("\nGo version: %s\n", gzhcligitforge.VersionInfo()["goVersion"])
		return nil
	},
}

func init() {
	rootCmd.AddCommand(versionCmd)
	cliutil.BindOutput(versionCmd, &versionFormat, true, false)

	versionCmd.Flags().BoolP("short", "s", false, "Print only the version number")
}
