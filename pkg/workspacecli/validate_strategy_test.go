// Copyright (c) 2025 Gizzahub
// SPDX-License-Identifier: MIT

package workspacecli

import (
	"strings"
	"testing"
)

func TestValidateStrategyRenamedClone(t *testing.T) {
	result := &ValidationResult{}
	validateStrategy(map[string]any{"strategy": "clone"}, result)
	if len(result.Errors) != 0 {
		t.Errorf("errors = %v, want none", result.Errors)
	}
	if len(result.Warnings) != 1 || !strings.Contains(result.Warnings[0], "strategy: reclone") {
		t.Errorf("warnings = %v, want one naming reclone", result.Warnings)
	}
}
