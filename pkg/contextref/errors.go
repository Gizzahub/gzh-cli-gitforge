// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package contextref

import "errors"

var (
	errPath            = errors.New("entrypoint path rejected")
	errSymlink         = errors.New("symlink rejected")
	errNonRegular      = errors.New("non-regular file rejected")
	errLimit           = errors.New("size limit exceeded")
	errHostileYAML     = errors.New("hostile yaml rejected")
	errMultipleDocs    = errors.New("multiple yaml documents rejected")
	errUnsupportedOpen = errors.New("secure open is unavailable on this platform")
	errChanged         = errors.New("file identity changed during read")
	errNotGit          = errors.New("not a git repository")
)
