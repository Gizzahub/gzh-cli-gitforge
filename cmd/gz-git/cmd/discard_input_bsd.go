// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

//go:build darwin || dragonfly || freebsd || netbsd || openbsd

package cmd

import (
	"os"

	"golang.org/x/sys/unix"
)

// discardPendingInput drops what was typed on a terminal but not read yet.
func discardPendingInput(file *os.File) error {
	return unix.IoctlSetPointerInt(int(file.Fd()), unix.TIOCFLUSH, unix.TCIFLUSH)
}
