// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package integrate

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/gizzahub/gzh-cli-gitforge/internal/gitcmd"
)

type gitRepo struct {
	exec             *gitcmd.Executor
	dir              string
	isolatedJudgment bool
}

func newGitRepo(exec *gitcmd.Executor, dir string) gitRepo {
	return gitRepo{exec: exec, dir: dir}
}

func (g gitRepo) run(ctx context.Context, args ...string) (*gitcmd.Result, error) {
	return g.runInput(ctx, "", args...)
}

func (g gitRepo) runInput(ctx context.Context, input string, args ...string) (*gitcmd.Result, error) {
	var res *gitcmd.Result
	var err error
	if g.isolatedJudgment {
		res, err = g.exec.RunWithEnvInput(ctx, g.dir, releaseJudgmentEnv(), input,
			append([]string{"--no-lazy-fetch", "--no-replace-objects"}, args...)...)
	} else {
		res, err = g.exec.RunWithEnvInput(ctx, g.dir, nil, input, args...)
	}
	if err != nil {
		return res, fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return res, nil
}

func (g gitRepo) output(ctx context.Context, args ...string) (string, error) {
	if g.isolatedJudgment {
		result, err := g.run(ctx, args...)
		if err != nil {
			return "", err
		}
		if result.ExitCode != 0 {
			return "", fmt.Errorf("git %s exited %d: %s", strings.Join(args, " "), result.ExitCode, strings.TrimSpace(result.Stderr))
		}
		return strings.TrimSpace(result.Stdout), nil
	}
	out, err := g.exec.RunOutput(ctx, g.dir, args...)
	if err != nil {
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(out), nil
}

func (g gitRepo) toplevel(ctx context.Context) (string, error) {
	return g.output(ctx, "rev-parse", "--show-toplevel")
}

// openReceiptRepo binds a receipt query or cleanup to the worktree and
// common directory reported by the same Git invocation. Each later mutation
// still obtains its own evidence at the point of use.
func openReceiptRepo(ctx context.Context, exec *gitcmd.Executor, repoPath string) (gitRepo, string, error) {
	dir := strings.TrimSpace(repoPath)
	if dir == "" {
		dir = "."
	}
	g := newGitRepo(exec, dir)
	result, err := g.run(ctx, "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-common-dir")
	if err != nil {
		return gitRepo{}, "", err
	}
	if result.ExitCode != 0 {
		return gitRepo{}, "", fmt.Errorf("resolve repository paths: %s", strings.TrimSpace(result.Stderr))
	}
	root, common, err := parseReceiptPaths(result.Stdout)
	if err != nil {
		return gitRepo{}, "", err
	}
	g.dir = root
	return g, common, nil
}

func parseReceiptPaths(raw string) (root, common string, err error) {
	root, rest, ok := strings.Cut(raw, "\n")
	common, end, terminated := strings.Cut(rest, "\n")
	if !ok || !terminated || end != "" || !filepath.IsAbs(root) || !filepath.IsAbs(common) {
		return "", "", fmt.Errorf("expected two absolute repository paths from git rev-parse")
	}
	return root, common, nil
}

func (g gitRepo) remotes(ctx context.Context) ([]string, error) {
	res, err := g.run(ctx, "remote")
	if err != nil {
		return nil, err
	}
	if res.ExitCode != 0 {
		return nil, nil
	}
	return splitNonEmpty(res.Stdout), nil
}

func (g gitRepo) refNames(ctx context.Context) ([]string, error) {
	res, err := g.run(ctx, "for-each-ref", "--format=%(refname)", "refs/heads", "refs/remotes")
	if err != nil {
		return nil, err
	}
	if res.ExitCode != 0 {
		return nil, fmt.Errorf("git for-each-ref failed: %s", strings.TrimSpace(res.Stderr))
	}
	return splitNonEmpty(res.Stdout), nil
}

func (g gitRepo) revParse(ctx context.Context, rev string) (sha string, ok bool, err error) {
	res, err := g.run(ctx, "rev-parse", "--verify", "--quiet", rev+"^{commit}")
	if err != nil {
		return "", false, err
	}
	if res.ExitCode != 0 {
		return "", false, nil
	}
	sha = strings.TrimSpace(res.Stdout)
	return sha, sha != "", nil
}

func (g gitRepo) symbolicRef(ctx context.Context, name string) (ref string, ok bool, err error) {
	res, err := g.run(ctx, "symbolic-ref", "--quiet", "--short", name)
	if err != nil {
		return "", false, err
	}
	if res.ExitCode != 0 {
		return "", false, nil
	}
	out := strings.TrimSpace(res.Stdout)
	return out, out != "", nil
}

func (g gitRepo) fetchPrune(ctx context.Context, remote string) error {
	return g.fetchPruneForPlan(ctx, remote, false)
}

func (g gitRepo) fetchPruneForPlan(ctx context.Context, remote string, pinnedRun bool) error {
	// --no-tags keeps the declared footprint honest. Without it, git's default
	// tag auto-follow creates a local tag for any tag that points at history
	// this fetch downloaded, which is a refs write the plan commands do not
	// declare.
	args := []string{"fetch", remote, "--prune", "--quiet", "--no-tags"}
	// A pinned run refreshes again before writing. Leave housekeeping
	// to that fetch, even when both observations return the same refs.
	if pinnedRun {
		args = append(args, "--no-auto-maintenance")
	}
	res, err := g.run(ctx, args...)
	if err != nil {
		return err
	}
	if res.ExitCode != 0 {
		return fmt.Errorf("git fetch %s --prune --no-tags failed: %s", remote, strings.TrimSpace(res.Stderr))
	}
	return nil
}

func (g gitRepo) aheadBehind(ctx context.Context, left, right string) (ahead, behind int, err error) {
	out, err := g.output(ctx, "rev-list", "--left-right", "--count", left+"..."+right)
	if err != nil {
		return 0, 0, err
	}
	return parseAheadBehind(out)
}

func (g gitRepo) mergeBase(ctx context.Context, a, b string) (string, error) {
	return g.output(ctx, "merge-base", a, b)
}

func (g gitRepo) revCount(ctx context.Context, revRange string) (int, error) {
	out, err := g.output(ctx, "rev-list", "--count", revRange)
	if err != nil {
		return 0, err
	}
	n, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil {
		return 0, fmt.Errorf("parse rev-list count %q: %w", out, err)
	}
	return n, nil
}

func (g gitRepo) mergeTreeClean(ctx context.Context, a, b string) (bool, error) {
	res, err := g.run(ctx, "merge-tree", "--write-tree", a, b)
	if err != nil {
		return false, err
	}
	return res.ExitCode == 0, nil
}

func (g gitRepo) commitTime(ctx context.Context, rev string) (int64, error) {
	out, err := g.output(ctx, "log", "-1", "--format=%ct", rev)
	if err != nil {
		return 0, err
	}
	n, err := strconv.ParseInt(strings.TrimSpace(out), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("parse commit time %q: %w", out, err)
	}
	return n, nil
}

func (g gitRepo) currentBranch(ctx context.Context) (string, error) {
	return g.output(ctx, "rev-parse", "--abbrev-ref", "HEAD")
}

// branchPair binds the abbreviated HEAD to the other value from the
// same Git invocation. Do not split paths on whitespace or accept extra rows.
func (g gitRepo) branchPair(ctx context.Context, common bool) (identity, branch string, err error) {
	args := []string{"rev-parse", "HEAD", "--abbrev-ref", "HEAD"}
	if common {
		args = []string{"rev-parse", "--path-format=absolute", "--git-common-dir", "--abbrev-ref", "HEAD"}
	}
	r, err := g.run(ctx, args...)
	if err != nil {
		return "", "", err
	}
	if r.ExitCode != 0 {
		return "", "", fmt.Errorf("resolve HEAD identity: %s", strings.TrimSpace(r.Stderr))
	}
	return parseBranchPair(r.Stdout, common)
}

func parseBranchPair(raw string, common bool) (identity, branch string, err error) {
	first, rest, ok := strings.Cut(raw, "\n")
	branch, end, terminated := strings.Cut(rest, "\n")
	if !ok || !terminated || end != "" || branch == "" {
		return "", "", fmt.Errorf("expected exactly two HEAD identity fields")
	}
	if common {
		if !filepath.IsAbs(first) {
			return "", "", fmt.Errorf("expected absolute git common directory")
		}
	} else if oid, err := NormalizeExpectSource(first); err != nil || oid != first {
		return "", "", fmt.Errorf("expected a full HEAD object ID")
	}
	return first, branch, nil
}

func (g gitRepo) headSHA(ctx context.Context) (string, error) {
	return g.output(ctx, "rev-parse", "HEAD")
}

func (g gitRepo) porcelain(ctx context.Context) (string, error) {
	res, err := g.run(ctx, "status", "--porcelain")
	if err != nil {
		return "", err
	}
	if res.ExitCode != 0 {
		return "", fmt.Errorf("git status --porcelain failed: %s", strings.TrimSpace(res.Stderr))
	}
	return res.Stdout, nil
}

func (g gitRepo) upstreamSHA(ctx context.Context, branch string) (sha string, ok bool, err error) {
	return g.revParse(ctx, branch+"@{upstream}")
}

func (g gitRepo) upstreamName(ctx context.Context, branch string) (name string, ok bool, err error) {
	res, err := g.run(ctx, "rev-parse", "--abbrev-ref", "--symbolic-full-name", branch+"@{upstream}")
	if err != nil {
		return "", false, err
	}
	if res.ExitCode != 0 {
		return "", false, nil
	}
	name = strings.TrimSpace(res.Stdout)
	return name, name != "", nil
}

func (g gitRepo) branchRemote(ctx context.Context, branch string) (string, error) {
	res, err := g.run(ctx, "config", "--get", "branch."+branch+".remote")
	if err != nil {
		return "", err
	}
	if res.ExitCode != 0 {
		return "", nil
	}
	return strings.TrimSpace(res.Stdout), nil
}

func (g gitRepo) isAncestor(ctx context.Context, ancestor, tip string) (bool, error) {
	res, err := g.run(ctx, "merge-base", "--is-ancestor", ancestor, tip)
	if err != nil {
		return false, err
	}
	return res.ExitCode == 0, nil
}

func parseAheadBehind(raw string) (ahead, behind int, err error) {
	raw = strings.TrimSpace(raw)
	parts := strings.Fields(raw)
	if len(parts) != 2 {
		return 0, 0, fmt.Errorf("unexpected rev-list count %q", raw)
	}
	ahead, err = strconv.Atoi(parts[0])
	if err != nil {
		return 0, 0, fmt.Errorf("parse ahead %q: %w", parts[0], err)
	}
	behind, err = strconv.Atoi(parts[1])
	if err != nil {
		return 0, 0, fmt.Errorf("parse behind %q: %w", parts[1], err)
	}
	return ahead, behind, nil
}

func splitNonEmpty(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	lines := strings.Split(raw, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

// preferredRemote picks the remote queue/check/run should talk to.
// origin wins when it exists; otherwise a single remote; otherwise the first.
func preferredRemote(remotes []string) string {
	if isRemoteName("origin", remotes) {
		return "origin"
	}
	if len(remotes) == 1 {
		return remotes[0]
	}
	if len(remotes) > 0 {
		return remotes[0]
	}
	return ""
}
