//go:build darwin || linux || freebsd || openbsd || netbsd || dragonfly

// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package integrate

import (
	"os"
	"syscall"
)

func tryCIReclaimLock(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
}
