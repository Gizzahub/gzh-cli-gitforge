//go:build !darwin && !linux && !freebsd && !openbsd && !netbsd && !dragonfly

// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package integrate

import (
	"errors"
	"os"
)

func tryCIReclaimLock(*os.File) error { return errors.New("CI reclaim locking is unsupported") }
