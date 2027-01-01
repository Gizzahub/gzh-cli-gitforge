// Copyright (c) 2025 Gizzahub
// SPDX-License-Identifier: MIT

package cliutil

import (
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
)

var renamedStrategyNotice sync.Once

// WarnRenamedStrategy tells the user on stderr that the sync strategy "clone"
// is now named "reclone". source is the flag or config file that used value.
// One notice is printed per process: a single parent config can hand the old
// name to many child configs.
func WarnRenamedStrategy(value, source string) {
	if notice := renamedStrategyText(value, source); notice != "" {
		renamedStrategyNotice.Do(func() { writeNotice(os.Stderr, notice) })
	}
}

func renamedStrategyText(value, source string) string {
	if !strings.EqualFold(value, "clone") {
		return ""
	}
	return fmt.Sprintf("Warning: sync strategy %q, used by %s, is now named \"reclone\"; rename it there or in the parent config it comes from", value, source)
}

func writeNotice(w io.Writer, notice string) {
	fmt.Fprintln(w, notice)
}
