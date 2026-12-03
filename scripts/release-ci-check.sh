#!/bin/bash
# Check CI for the exact candidate. Publishing additionally requires HEAD
# to be the current target tip and its CI to have run on the target branch.

set -u

publish=false
if [ "${1:-}" = --publish ]; then
	publish=true
	shift
fi
if [ "$#" -lt 1 ] || [ "$#" -gt 2 ]; then
	echo "usage: release-ci-check.sh [--publish] origin/<target-branch> [<workflow>]" >&2
	exit 2
fi
ref=$1
workflow=${2:-CI}

if ! command -v gh >/dev/null 2>&1; then
	echo "release CI check: gh not found; it is required to read the CI result" >&2
	exit 2
fi

if [[ "$ref" != origin/* ]] || ! git check-ref-format "refs/heads/${ref#origin/}" >/dev/null; then
	echo "release CI check: target must be an origin branch" >&2
	exit 2
fi
branch=${ref#origin/}
remote_ref="refs/heads/$branch"
if ! origin_url=$(git config --get-all remote.origin.url); then
	echo "release CI check: cannot read origin URL" >&2
	exit 2
fi
case "$origin_url" in
	https://github.com/*|ssh://git@github.com/*) repository=${origin_url#*github.com/} ;;
	git@github.com:*) repository=${origin_url#git@github.com:} ;;
	*) repository='' ;;
esac
repository=${repository%.git}
if [[ ! "$repository" =~ ^[a-zA-Z0-9-]+/[a-zA-Z0-9_.-]+$ ]]; then
	echo "release CI check: origin must identify one GitHub repository" >&2
	exit 2
fi
if ! target=$(git --no-replace-objects rev-parse --verify "refs/remotes/$ref^{commit}") ||
	! candidate=$(git --no-replace-objects rev-parse --verify 'HEAD^{commit}'); then
	echo "release CI check: could not resolve candidate and target commits" >&2
	exit 2
fi
if ! observed=$(git ls-remote --exit-code --refs origin "$remote_ref"); then
	echo "release CI check: cannot read $remote_ref on origin" >&2
	exit 2
fi
if [ "$observed" != "$target"$'\t'"$remote_ref" ]; then
	echo "release CI check: $ref differs from origin; fetch and revalidate the candidate" >&2
	exit 1
fi
if ! git --no-replace-objects merge-base --is-ancestor "$target" "$candidate"; then
	echo "release CI check: $candidate cannot fast-forward $ref at $target" >&2
	exit 1
fi

args=(--commit "$candidate" --workflow "$workflow" --event push --limit 1)
if "$publish"; then
	if [ "$candidate" != "$target" ]; then
		echo "release CI check: publishing requires HEAD at the current $ref tip $target" >&2
		exit 1
	fi
	args+=(--branch "$branch")
fi

if ! run=$(gh run list --repo "github.com/$repository" "${args[@]}" --json headSha,status,conclusion,url \
	--jq '.[0] | select(.) | "\(.headSha)|\(.status)|\(.conclusion)|\(.url)"'); then
	echo "release CI check: could not query $workflow runs for $candidate" >&2
	exit 2
fi

if [ -z "$run" ]; then
	echo "release CI check: no $workflow push run for $candidate" >&2
	exit 1
fi

# A run in progress has an empty conclusion, so the fields are not split on spaces.
IFS='|' read -r checked status conclusion url <<<"$run"
if [ "$checked" != "$candidate" ]; then
	echo "release CI check: CI returned a different commit than $candidate" >&2
	exit 2
fi
if [ "$status" != completed ]; then
	echo "release CI check: $workflow for $candidate is $status: $url" >&2
	exit 1
fi
if [ "$conclusion" != success ]; then
	echo "release CI check: $workflow for $candidate concluded $conclusion: $url" >&2
	exit 1
fi
echo "release CI check: $workflow passed for $candidate"
