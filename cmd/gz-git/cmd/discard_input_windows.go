// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package cmd

import (
	"os"

	"golang.org/x/sys/windows"
)

// discardPendingInput drops what was typed on a terminal but not read yet.
func discardPendingInput(file *os.File) error {
	return windows.FlushConsoleInputBuffer(windows.Handle(file.Fd()))
}
