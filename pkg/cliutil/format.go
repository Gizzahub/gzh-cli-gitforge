// Copyright (c) 2025 Gizzahub
// SPDX-License-Identifier: MIT

package cliutil

import (
	"fmt"
	"slices"
	"strings"
)

// CoreFormats contains the default formats supported by all commands.
var CoreFormats = []string{"default", "compact", "json", "llm"}

// TabularFormats contains formats meant for tabular data output.
var TabularFormats = []string{"default", "compact", "json", "llm", "table", "csv", "markdown"}

// ValidateFormat checks if the given format is in the allowed list.
func ValidateFormat(format string, allowed []string) error {
	if slices.Contains(allowed, format) || IsDocument(format) && slices.Contains(allowed, "json") {
		return nil
	}
	return fmt.Errorf("invalid format: %s (allowed: %s)", format, strings.Join(allowed, ", "))
}

// IsMachineFormat returns true for formats intended for machine consumption.
func IsMachineFormat(format string) bool {
	f := strings.ToLower(format)
	return IsDocument(f) || f == "llm" || f == "csv"
}
