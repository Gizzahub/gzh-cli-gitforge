// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package gitcmd

import "fmt"

// TagPushArgs returns the git arguments that push one tag to remote, or every
// tag when name is empty. A bare name could also select a branch, so a named
// push uses the full ref. push.followTags must not add other tags to it.
func TagPushArgs(remote, name string) ([]string, error) {
	if name == "" {
		return []string{"push", remote, "--tags"}, nil
	}
	if err := SanitizeBranchName(name); err != nil {
		return nil, fmt.Errorf("invalid tag name: %w", err)
	}
	return []string{"push", "--no-follow-tags", remote, "refs/tags/" + name}, nil
}
