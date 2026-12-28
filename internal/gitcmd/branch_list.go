// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package gitcmd

import (
	"fmt"
	"strings"
)

// BranchListFormat omits worktree paths and commit subjects. Both can contain
// the punctuation git branch -vv uses to delimit tracking information.
// Git ref names cannot contain NUL or newline.
const BranchListFormat = "--format=%(refname)%00%(objectname:short)%00%(HEAD)%00%(upstream:short)%00%(upstream:track,nobracket)"

// BranchRecord holds one local or remote-tracking ref from BranchListFormat.
type BranchRecord struct {
	Ref, Name, SHA, Upstream string
	IsHead, IsRemote         bool
	AheadBy, BehindBy        int
}

// ParseBranchList rejects malformed rows rather than reporting a partial list.
func ParseBranchList(output string) ([]BranchRecord, error) {
	var branches []BranchRecord
	for line := range strings.Lines(output) {
		branch, err := parseBranchLine(strings.TrimSuffix(line, "\n"))
		if err != nil {
			return nil, err
		}
		if branch.Name != "" {
			branches = append(branches, *branch)
		}
	}
	return branches, nil
}

func parseBranchLine(line string) (*BranchRecord, error) {
	fields := strings.Split(line, "\x00")
	if len(fields) != 5 || fields[1] == "" || (fields[2] != "*" && fields[2] != " ") {
		return nil, fmt.Errorf("invalid git branch record %q", line)
	}
	b := &BranchRecord{Ref: fields[0], SHA: fields[1], IsHead: fields[2] == "*", Upstream: fields[3]}
	switch {
	case strings.HasPrefix(b.Ref, "refs/heads/"):
		b.Name = strings.TrimPrefix(b.Ref, "refs/heads/")
	case strings.HasPrefix(b.Ref, "refs/remotes/"):
		b.IsRemote = true
		b.Name = strings.TrimPrefix(b.Ref, "refs/remotes/")
	case b.IsHead && strings.HasPrefix(b.Ref, "("):
		// git branch also lists a detached HEAD, which is not a branch.
		return b, nil
	default:
		return nil, fmt.Errorf("unexpected branch ref %q", b.Ref)
	}
	if b.Name == "" {
		return nil, fmt.Errorf("empty branch name in %q", b.Ref)
	}
	b.AheadBy, b.BehindBy = parseAheadBehindFromStatus(fields[4])
	return b, nil
}

// parseAheadBehindFromStatus parses "ahead 2, behind 3" or "ahead 2" or "behind 3".
func parseAheadBehindFromStatus(status string) (ahead, behind int) {
	status = strings.TrimSpace(status)

	// Parse "ahead N" (defaults to 0 on parse failure)
	if strings.Contains(status, "ahead") {
		_, _ = fmt.Sscanf(extractNumber(status, "ahead"), "%d", &ahead) //nolint:errcheck // default 0 on parse failure is correct behavior
	}

	// Parse "behind N" (defaults to 0 on parse failure)
	if strings.Contains(status, "behind") {
		_, _ = fmt.Sscanf(extractNumber(status, "behind"), "%d", &behind) //nolint:errcheck // default 0 on parse failure is correct behavior
	}

	return ahead, behind
}

// extractNumber extracts the number following a keyword.
func extractNumber(s, keyword string) string {
	_, after, ok := strings.Cut(s, keyword)
	if !ok {
		return "0"
	}

	// Skip the keyword and any spaces
	rest := strings.TrimSpace(after)

	// Extract digits
	var num strings.Builder
	for _, c := range rest {
		if c >= '0' && c <= '9' {
			num.WriteRune(c)
		} else if num.Len() > 0 {
			break
		}
	}

	if num.Len() == 0 {
		return "0"
	}
	return num.String()
}
