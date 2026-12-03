// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package integrate

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/gizzahub/gzh-cli-gitforge/internal/gitcmd"
)

// PinnedRefReclaim identifies a task branch and its approved landing on origin.
// The caller owns execution identity and authorization.
type PinnedRefReclaim struct {
	RepoPath   string
	Endpoint   string
	TaskRef    string
	LandingRef string
	Expected   string
}

// ReclaimPinnedRef removes the remote task ref only at the approved commit.
// An interrupted caller can retry the same request and prove absence live.
func ReclaimPinnedRef(ctx context.Context, exec *gitcmd.Executor, request PinnedRefReclaim) error {
	task, taskHead := strings.CutPrefix(request.TaskRef, "refs/heads/")
	if !taskHead || !strings.HasPrefix(task, "dev/") || gitcmd.SanitizeBranchName(task) != nil {
		return errors.New("pinned reclaim requires a full refs/heads/dev/ task ref")
	}
	landing, landingHead := strings.CutPrefix(request.LandingRef, "refs/heads/")
	if !landingHead || strings.HasPrefix(landing, "dev/") || gitcmd.SanitizeBranchName(landing) != nil {
		return errors.New("pinned reclaim requires a full landing branch ref outside the task namespace")
	}
	if !fullObjectID(request.Expected) || isNullPushOID(request.Expected) {
		return errors.New("pinned reclaim requires a full non-zero expected commit ID")
	}
	g, endpoint, err := pinnedRefOrigin(ctx, exec, request.RepoPath, request.Endpoint)
	if err != nil {
		return err
	}
	landingSHA, err := observePinnedReclaimRef(ctx, g, endpoint, request.LandingRef)
	if err != nil {
		return err
	}
	if len(landingSHA) != len(request.Expected) {
		return errors.New("remote landing ref is missing or differs in object format")
	}
	contains, err := releaseCandidateAncestor(ctx, g, request.Expected, landingSHA)
	if err != nil {
		return fmt.Errorf("verify remote landing: %w", err)
	}
	if !contains {
		return errors.New("remote landing ref does not contain the recorded task commit")
	}
	tip, err := observePinnedReclaimRef(ctx, g, endpoint, request.TaskRef)
	if err != nil || tip == "" {
		return err
	}
	if tip != request.Expected {
		return fmt.Errorf("%w: remote task ref moved from %s to %s", ErrTargetMismatch, request.Expected, tip)
	}
	if err := refuseRemoteDefaultReclaim(ctx, g, endpoint, request.TaskRef); err != nil {
		return err
	}
	if err := requireSoleRefPush(ctx, g, "origin"); err != nil {
		return err
	}
	args, destination, err := pushCommand(ctx, g, endpoint, "origin")
	if err != nil {
		return err
	}
	lease := "--force-with-lease=" + request.TaskRef + ":" + request.Expected
	result, err := g.run(ctx, append(args, "--no-follow-tags", "--recurse-submodules=no", lease, destination, ":"+request.TaskRef)...)
	if err != nil || result.ExitCode != 0 {
		return fmt.Errorf("delete remote task ref at its recorded commit: %s", gitCmdDetail(result, err))
	}
	tip, err = observePinnedReclaimRef(ctx, g, endpoint, request.TaskRef)
	if err != nil {
		return err
	}
	if tip != "" {
		return errors.New("remote task ref remains present after reclaim")
	}
	return nil
}

// An empty successful response is insufficient. Exit 2 is Git's no-match
// result for --exit-code, and any returned record must name exactly this ref.
func observePinnedReclaimRef(ctx context.Context, g gitRepo, endpoint, ref string) (string, error) {
	result, err := g.run(ctx, "ls-remote", "--exit-code", "--refs", endpoint, ref)
	if err != nil {
		return "", err
	}
	fields := strings.Fields(result.Stdout)
	if result.ExitCode == 2 && len(fields) == 0 {
		return "", nil
	}
	if result.ExitCode != 0 || len(fields) != 2 || fields[1] != ref ||
		!fullObjectID(fields[0]) || isNullPushOID(fields[0]) {
		return "", fmt.Errorf("could not verify exact remote ref %s (exit %d)", ref, result.ExitCode)
	}
	return fields[0], nil
}

func refuseRemoteDefaultReclaim(ctx context.Context, g gitRepo, endpoint, taskRef string) error {
	head, err := g.output(ctx, "ls-remote", "--symref", "--exit-code", endpoint, "HEAD")
	if err != nil {
		return fmt.Errorf("observe remote default branch: %w", err)
	}
	fields := strings.Fields(head)
	if len(fields) != 5 || fields[0] != "ref:" || !strings.HasPrefix(fields[1], "refs/heads/") ||
		fields[2] != "HEAD" || !fullObjectID(fields[3]) || fields[4] != "HEAD" {
		return errors.New("remote default branch could not be confirmed")
	}
	if fields[1] == taskRef {
		return errors.New("refusing to reclaim the remote default branch")
	}
	return nil
}
