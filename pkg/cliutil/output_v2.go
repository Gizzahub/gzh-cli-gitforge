// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package cliutil

import (
	"fmt"
	"io"
	"slices"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/gizzahub/gzh-cli-core/cli"
)

// Keep the renderer's string interface for existing library callers. Only
// the flag resolver produces v2 modes. A summary without a projection keeps
// the complete document.
var documentModes = map[string]cli.OutputOptions{
	"json":                 {Format: "json"},
	"json-compact":         {Format: "json", Compact: true},
	"json-summary":         {Format: "json", Summary: true},
	"json-summary-compact": {Format: "json", Summary: true, Compact: true},
	"yaml":                 {Format: "yaml"},
}

// IsDocument identifies a single-document rendering mode.
func IsDocument(format string) bool {
	_, ok := documentModes[format]
	return ok
}

// IsSummary reports whether a command may project its result.
func IsSummary(format string) bool {
	return documentModes[format].Summary
}

// WriteDocument writes one document through the core renderer.
func WriteDocument(w io.Writer, format string, data any) error {
	options, ok := documentModes[format]
	if !ok {
		return fmt.Errorf("invalid document format %q", format)
	}
	return cli.NewOutput().SetWriter(w).SetOptions(options).Print(data)
}

var outputNames = []string{"output", "format", "json", "llm", "summary", "full", "compact", "pretty"}

// HasOutputSelection distinguishes explicit flags from environment defaults.
func HasOutputSelection(cmd *cobra.Command) bool {
	for _, name := range outputNames {
		if cmd.Flags().Changed(name) {
			return true
		}
	}
	return false
}

// BindOutput connects the core selection to a command's existing renderer.
// automatic enables environment defaults on queries that can safely use them.
// compactTable names the optional human presentation independently of JSON layout.
func BindOutput(cmd *cobra.Command, format *string, automatic, compactTable bool) {
	var table bool
	if compactTable {
		cmd.Flags().BoolVar(&table, "compact-table", false, "Use a short human-readable table")
	}
	bindSelection(cmd, func(opts cli.OutputOptions) error {
		if (!automatic || table) && !HasOutputSelection(cmd) {
			opts = cli.OutputOptions{Format: "text"}
		}
		if table && opts.Format != "text" {
			return fmt.Errorf("--compact-table requires text output")
		}
		if opts.Format == "text" {
			*format = "default"
			if table {
				*format = "compact"
			}
			return nil
		}
		for mode, selection := range documentModes {
			if selection == opts {
				*format = mode
				return nil
			}
		}
		return fmt.Errorf("unsupported output selection")
	})
}

// BindProtocol reserves --json for an existing wire protocol. The protocol
// owns serialization and has no environment defaults or layout overrides.
func BindProtocol(cmd *cobra.Command, enabled *bool, jsonOnly bool) {
	help := cmd.Long
	if help == "" {
		help = cmd.Short
	}
	bindSelection(cmd, func(_ cli.OutputOptions) error {
		for _, name := range outputNames {
			if name != "json" && cmd.Flags().Changed(name) {
				return fmt.Errorf("fixed protocol supports only --json")
			}
		}
		*enabled = jsonOnly || cmd.Flags().Lookup("json").Value.String() == "true"
		return nil
	})
	cmd.Long = help + "\n\nOutput: fixed JSON protocol (--json)."
	for _, name := range outputNames {
		if name != "json" {
			cmd.Flags().Lookup(name).Hidden = true
		}
	}
	flag := cmd.Flags().Lookup("json")
	flag.Usage = "Print the fixed JSON protocol document"
	if jsonOnly {
		flag.Usage = "JSON is the only output"
	}
}

func bindSelection(cmd *cobra.Command, apply func(cli.OutputOptions) error) {
	flags := new(cli.OutputV2Flags)
	cli.AddOutputV2Flags(cmd, flags)
	lead := cmd.Flags().Lookup("output")
	lead.Value = &outputValue{Value: lead.Value, flags: flags}
	args := cmd.Args
	cmd.Args = func(c *cobra.Command, values []string) error {
		if err := args(c, values); err != nil {
			return err
		}
		opts, err := flags.Resolve()
		if err != nil {
			return err
		}
		return apply(opts)
	}
}

// Reused Cobra roots retain the core's duplicate-option state across calls.
// Reset only the current renderer's values, retaining command registrations.
type outputValue struct {
	pflag.Value
	flags *cli.OutputV2Flags
}

// ResetOutput clears one command selection before reusing its Cobra tree.
func ResetOutput(cmd *cobra.Command) {
	lead := cmd.Flags().Lookup("output")
	if lead == nil {
		return
	}
	value, ok := lead.Value.(*outputValue)
	if !ok {
		return
	}
	cli.AddOutputV2Flags(&cobra.Command{}, value.flags)
	for _, name := range outputNames {
		cmd.Flags().Lookup(name).Changed = false
	}
}

// IsOutputFlag reports whether a name belongs to a document selection.
func IsOutputFlag(name string) bool {
	return slices.Contains(outputNames, name)
}

// Verbose reads inherited diagnostics from the hosting binary.
func Verbose(cmd *cobra.Command) bool {
	if cmd.Flags().Lookup("verbose") == nil {
		return false
	}
	enabled, err := cmd.Flags().GetBool("verbose")
	return err == nil && enabled
}
