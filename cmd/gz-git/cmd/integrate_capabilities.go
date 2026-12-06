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
	cmd := &cobra.Command{
		Use:   integrateCapabilitiesName,
		Short: "Print the integrate operations and flags as JSON",
		Long: cliutil.QuickStartHelp(`  # Read the machine contract
  gz-git integrate capabilities --json`) + `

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
	// JSON is the only output; --json is accepted like the other integrate
	// machine commands (integrate provision), so a caller can always pass it.
	cmd.Flags().Bool("json", true, "print JSON response")
	return cmd
}

// buildIntegrateCapabilities lists every available command below parent,
// except itself, keyed by its space-separated path under parent (for example
// "run" or "provision siblings acquire"), with its visible local flags as
// sorted "--name" strings. Group commands are listed like any other.
func buildIntegrateCapabilities(parent *cobra.Command, version string) IntegrateCapabilities {
	doc := IntegrateCapabilities{
		Schema:     IntegrateCapabilitiesSchema,
		Version:    version,
		Operations: []string{},
		Flags:      map[string][]string{},
	}
	collectIntegrateOperations(&doc, parent, "")
	sort.Strings(doc.Operations)
	return doc
}

func collectIntegrateOperations(doc *IntegrateCapabilities, parent *cobra.Command, prefix string) {
	for _, sub := range parent.Commands() {
		if !sub.IsAvailableCommand() || (prefix == "" && sub.Name() == integrateCapabilitiesName) {
			continue
		}
		path := prefix + sub.Name()
		flags := []string{}
		sub.LocalFlags().VisitAll(func(f *pflag.Flag) {
			if !f.Hidden && f.Name != "help" {
				flags = append(flags, "--"+f.Name)
			}
		})
		sort.Strings(flags)
		doc.Operations = append(doc.Operations, path)
		doc.Flags[path] = flags
		collectIntegrateOperations(doc, sub, path+" ")
	}
}

func init() {
	integrateCmd.AddCommand(newIntegrateCapabilitiesCommand())
}
