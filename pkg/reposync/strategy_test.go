// Copyright (c) 2025 Gizzahub
// SPDX-License-Identifier: MIT

package reposync

import "testing"

func TestParseStrategyReclone(t *testing.T) {
	for _, value := range []string{"reclone", "clone", "Reclone", "CLONE"} {
		got, err := ParseStrategy(value)
		if err != nil || got != StrategyReclone {
			t.Errorf("ParseStrategy(%q) = %q, %v, want %q", value, got, err, StrategyReclone)
		}
	}
}
