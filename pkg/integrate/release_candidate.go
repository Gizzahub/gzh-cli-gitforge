// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package integrate

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/gizzahub/gzh-cli-gitforge/internal/gitcmd"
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

func pushTransport(ctx context.Context, g gitRepo, remoteName, endpoint, targetRef string) (args []string, destination string, err error) {
	if !g.isolatedJudgment {
		return []string{"push"}, endpoint, nil
	}
	config, err := pinnedReleasePushConfig(ctx, g, remoteName, endpoint, targetRef)
	if err != nil {
		return nil, "", err
	}
	// Use the same default receive command as a push to the literal URL.
	return append(config, "push", "--receive-pack=git-receive-pack"), remoteName, nil
}

func pinnedReleasePushConfig(ctx context.Context, g gitRepo, remote, endpoint, targetRef string) ([]string, error) {
	if err := gitcmd.SanitizeRemoteName(remote); err != nil {
		return nil, err
	}
	fetchURL, err := g.output(ctx, "remote", "get-url", remote)
	if err != nil {
		return nil, err
	}
	fetchEndpoint, err := canonicalPushEndpoint(fetchURL)
	if err != nil {
		return nil, err
	}
	key := "remote." + remote + "."
	// Git passes the remote name to pre-push hooks only for named remotes.
	// Clear every inherited push URL before adding the single verified one.
	config := []string{
		"-c", key + "pushurl=",
		"-c", key + "pushurl=" + endpoint,
		"-c", key + "mirror=false",
	}
	if fetchEndpoint != endpoint {
		// The fetch endpoint did not receive this push. Exclude its tracking
		// ref for the leased target from this command's fetch refspecs.
		config = append(config, "-c", key+"fetch=^"+targetRef)
	}
	observed, err := g.run(ctx, append(config, "remote", "get-url", "--push", "--all", remote)...)
	if err != nil {
		return nil, err
	}
	url := strings.TrimSuffix(strings.TrimSuffix(observed.Stdout, "\n"), "\r")
	if observed.ExitCode != 0 || url != endpoint {
		return nil, fmt.Errorf("cannot bind named remote %s to the verified release push endpoint", remote)
	}
	return config, nil
}
