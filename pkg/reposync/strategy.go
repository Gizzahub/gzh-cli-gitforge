// Copyright (c) 2025 Gizzahub
// SPDX-License-Identifier: MIT

package reposync

import (
	"fmt"
	"strings"
)

// legacyReclone is the former name of StrategyReclone. Configs, flags and API
// callers that still use it get the same behavior.
const legacyReclone = "clone"

// ParseStrategy converts a user-supplied string into a Strategy enum.
// An empty value is DefaultStrategy.
func ParseStrategy(value string) (Strategy, error) {
	if value == "" {
		return DefaultStrategy, nil
	}

	switch strings.ToLower(value) {
	case "reset", "hard":
		return StrategyReset, nil
	case "pull":
		return StrategyPull, nil
	case "fetch":
		return StrategyFetch, nil
	case "rebase":
		return StrategyRebase, nil
	case "skip":
		return StrategySkip, nil
	case "reclone", legacyReclone:
		return StrategyReclone, nil
	default:
		return "", fmt.Errorf("unknown strategy %q", value)
	}
}

// String implements fmt.Stringer.
func (s Strategy) String() string {
	return string(s)
}
