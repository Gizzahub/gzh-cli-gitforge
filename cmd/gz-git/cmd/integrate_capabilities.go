// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package cmd

import (
	"encoding/json"
	"fmt"
	"sort"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/gizzahub/gzh-cli-gitforge/pkg/cliutil"
)

// IntegrateCapabilitiesSchema names the machine contract a task runtime reads
// instead of parsing help text. It changes only with an incompatible change
// to the document shape; new operations or flags are additive.
const IntegrateCapabilitiesSchema = "gz-git.integrate-capabilities/v1"

const integrateCapabilitiesName = "capabilities"

// IntegrateCapabilities is the gz-git.integrate-capabilities/v1 document.
type IntegrateCapabilities struct {
	Schema     string              `json:"schema"`
	Version    string              `json:"version"`
	Operations []string            `json:"operations"`
	Flags      map[string][]string `json:"flags"`
}

func newIntegrateCapabilitiesCommand() *cobra.Command {
	return &cobra.Command{
		Use:   integrateCapabilitiesName,
		Short: "Print the integrate operations and flags as JSON",
		Long: cliutil.QuickStartHelp(`  # Read the machine contract
  gz-git integrate capabilities`) + `

 Prints one ` + IntegrateCapabilitiesSchema + ` document on stdout.
 The operations and flags are read from the command definitions, so the
 document always matches what this binary accepts.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetEscapeHTML(false)
			if err := enc.Encode(buildIntegrateCapabilities(integrateCmd, appVersion)); err != nil {
				return cliutil.NewExitError(cliutil.ExitToolError, fmt.Errorf("encode capabilities: %w", err))
			}
			return nil
		},
	}
}

// buildIntegrateCapabilities lists every available subcommand of parent,
// except itself, with its visible local flags as sorted "--name" strings.
func buildIntegrateCapabilities(parent *cobra.Command, version string) IntegrateCapabilities {
	doc := IntegrateCapabilities{
		Schema:     IntegrateCapabilitiesSchema,
		Version:    version,
		Operations: []string{},
		Flags:      map[string][]string{},
	}
	for _, sub := range parent.Commands() {
		if !sub.IsAvailableCommand() || sub.Name() == integrateCapabilitiesName {
			continue
		}
		flags := []string{}
		sub.LocalFlags().VisitAll(func(f *pflag.Flag) {
			if !f.Hidden && f.Name != "help" {
				flags = append(flags, "--"+f.Name)
			}
		})
		sort.Strings(flags)
		doc.Operations = append(doc.Operations, sub.Name())
		doc.Flags[sub.Name()] = flags
	}
	sort.Strings(doc.Operations)
	return doc
}

func init() {
	integrateCmd.AddCommand(newIntegrateCapabilitiesCommand())
}
