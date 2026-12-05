// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

// Package contextref observes a repository's tracked context-reference
// manifest.
//
// It reports identity and state only. It launches no other program, does
// not load agent instructions, interpret Skill content, execute descriptor
// commands, or mutate Git configuration, the index, worktree files, modes,
// or hooks.
package contextref
