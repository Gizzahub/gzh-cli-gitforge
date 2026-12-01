// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package integrate

import (
	"context"
	"fmt"
	"os"
	"strings"
)

// releaseJudgmentEnv excludes grafts and environment-injected Git config from
// the candidate judgment. Git config in the repository remains in effect.
func releaseJudgmentEnv() []string {
	return []string{
		"GIT_GRAFT_FILE=" + os.DevNull,
		"GIT_NO_LAZY_FETCH=1",
		"GIT_CONFIG_COUNT=0",
		"GIT_CONFIG_PARAMETERS=",
	}
}

// releaseCandidateAncestor reads the original object graph without replacement
// refs or grafts. Missing objects fail closed and never trigger a lazy fetch.
func releaseCandidateAncestor(ctx context.Context, g gitRepo, ancestor, tip string) (bool, error) {
	g.isolatedJudgment = true
	result, err := g.run(ctx, "merge-base", "--is-ancestor", ancestor, tip)
	if err != nil {
		return false, fmt.Errorf("git merge-base: %w", err)
	}
	switch result.ExitCode {
	case 0:
		return true, nil
	case 1:
		return false, nil
	default:
		return false, fmt.Errorf("git merge-base exited %d: %s (release candidates require Git with --no-lazy-fetch)", result.ExitCode, strings.TrimSpace(result.Stderr))
	}
}
