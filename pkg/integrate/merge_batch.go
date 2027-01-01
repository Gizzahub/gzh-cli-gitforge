// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package integrate

import (
	"context"
	"strings"
)

type crossResult struct {
	clean bool
	err   error
}

func (g gitRepo) crossMergeResults(ctx context.Context, base string, tips []string) map[string]crossResult {
	results := make(map[string]crossResult, len(tips))
	var unique []string
	for _, tip := range tips {
		if _, seen := results[tip]; !seen {
			results[tip] = crossResult{}
			unique = append(unique, tip)
		}
	}
	if len(unique) > 1 {
		if input, ok := mergeInput(base, unique); ok {
			res, err := g.runInput(ctx, input, "merge-tree", "--write-tree", "--stdin", "-z", "--no-messages", "--name-only")
			if err == nil && res.ExitCode == 0 && parseMergeBatch(res.Stdout, unique, results) {
				return results
			}
		}
	}
	// Older Git and unrelated histories may reject the whole stream.
	// Preserve per-tip diagnostics and never trust a partial response.
	for _, tip := range unique {
		clean, err := g.mergeTreeClean(ctx, base, tip)
		results[tip] = crossResult{clean, err}
	}
	return results
}

func canonicalMergeOID(s string) bool {
	oid, err := NormalizeExpectSource(s)
	return err == nil && oid == s
}

func mergeInput(base string, tips []string) (string, bool) {
	if !canonicalMergeOID(base) {
		return "", false
	}
	var input strings.Builder
	for _, tip := range tips {
		if !canonicalMergeOID(tip) || len(tip) != len(base) {
			return "", false
		}
		input.WriteString(base + " " + tip + "\n")
	}
	return input.String(), true
}

// In --stdin mode status 1 means clean, 0 means conflicted. Each
// record ends with an empty field after the optional conflict paths.
func parseMergeBatch(raw string, tips []string, results map[string]crossResult) bool {
	for _, tip := range tips {
		record, rest, ok := strings.Cut(raw, "\x00\x00")
		if !ok {
			return false
		}
		raw = rest
		status, body, ok := strings.Cut(record, "\x00")
		tree, _, paths := strings.Cut(body, "\x00")
		if !ok || !canonicalMergeOID(tree) || len(tree) != len(tip) || (status != "0" && status != "1") || (status == "1" && paths) {
			return false
		}
		results[tip] = crossResult{clean: status == "1"}
	}
	return raw == ""
}
