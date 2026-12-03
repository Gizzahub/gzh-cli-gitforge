// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package integrate

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/gizzahub/gzh-cli-gitforge/internal/gitcmd"
)

// PinnedRefPush identifies one approved fast-forward on the provisioned
// origin. Endpoint is the independently configured publishing destination.
type PinnedRefPush struct {
	RepoPath string
	Endpoint string
	Ref      string
	Before   string
	After    string
}

// PushPinnedRef applies one fast-forward without integration checkout or
// reclaim. Approval and durable outcome reconciliation belong to the caller.
func PushPinnedRef(ctx context.Context, exec *gitcmd.Executor, request PinnedRefPush) error {
	branch, ok := strings.CutPrefix(request.Ref, "refs/heads/")
	if !ok {
		return errors.New("pinned ref push requires a full refs/heads target")
	}
	if err := gitcmd.SanitizeBranchName(branch); err != nil {
		return err
	}
	if !fullObjectID(request.Before) || !fullObjectID(request.After) ||
		isNullPushOID(request.Before) || isNullPushOID(request.After) ||
		len(request.Before) != len(request.After) || request.Before == request.After {
		return errors.New("pinned ref push requires two distinct non-zero commit IDs of the same hash format")
	}
	g, endpoint, err := pinnedRefOrigin(ctx, exec, request.RepoPath, request.Endpoint)
	if err != nil {
		return err
	}
	for _, oid := range []string{request.Before, request.After} {
		kind, err := g.output(ctx, "cat-file", "-t", oid)
		if err != nil || kind != "commit" {
			return fmt.Errorf("pinned object %s is not an available commit", oid)
		}
	}
	fastForward, err := releaseCandidateAncestor(ctx, g, request.Before, request.After)
	if err != nil {
		return err
	}
	if !fastForward {
		return errors.New("new commit is not a fast-forward of the expected old commit")
	}
	actual, err := exactRemoteSHA(ctx, g, endpoint, request.Ref)
	if err != nil {
		return err
	}
	if actual != request.Before {
		return fmt.Errorf("%w: %s is %s, expected %s", ErrTargetMismatch, request.Ref, actual, request.Before)
	}
	return pushFastForwardWithExpectedTarget(ctx, g, endpoint, "origin", true, request.After, branch, request.Before)
}

func pinnedRefOrigin(ctx context.Context, exec *gitcmd.Executor, path, requestedEndpoint string) (gitRepo, string, error) {
	var zero gitRepo
	if exec == nil || !filepath.IsAbs(path) {
		return zero, "", errors.New("pinned ref operation requires a Git executor and an absolute writer checkout")
	}
	if err := gitcmd.SanitizePath(path); err != nil {
		return zero, "", fmt.Errorf("invalid writer checkout: %w", err)
	}
	g := newGitRepo(exec, path)
	g.isolatedJudgment = true
	endpoint, err := validateBoundPushEndpoint(ctx, g, requestedEndpoint)
	if err != nil {
		return zero, "", err
	}
	configured, err := pushEndpoint(ctx, g, "origin")
	if err != nil {
		return zero, "", err
	}
	if configured != endpoint {
		return zero, "", errors.New("configured origin push endpoint does not match the provisioned endpoint")
	}
	if err := requireReleaseFetchEndpoint(ctx, g, "origin", endpoint); err != nil {
		return zero, "", err
	}
	return g, endpoint, nil
}

func isNullPushOID(oid string) bool {
	return strings.Trim(oid, "0") == ""
}
