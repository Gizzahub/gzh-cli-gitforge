// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package cmd

import (
	"os"

	"golang.org/x/sys/unix"
)

// discardPendingInput drops what was typed on a terminal but not read yet.
func discardPendingInput(file *os.File) error {
	return unix.IoctlSetInt(int(file.Fd()), unix.TCFLSH, unix.TCIFLUSH)
}
