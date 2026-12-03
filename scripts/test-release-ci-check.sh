#!/bin/bash
# Exercise release admission and publication checks against a bare origin
# and a fake gh that records the requested commit and branch.

set -eu

here=$(cd "$(dirname "$0")" && pwd -P)
check_script="$here/release-ci-check.sh"
tmpdir=$(mktemp -d "${TMPDIR:-/tmp}/gz-git-release-ci.XXXXXX")
trap 'rm -rf "$tmpdir"' EXIT

failures=0
repo="$tmpdir/repo"
origin="$tmpdir/origin.git"
origin_url=git@github.com:example/gz-git.git
fakebin="$tmpdir/fakebin"
onlygit="$tmpdir/onlygit"

g() {
	git -C "$repo" -c user.name=t -c user.email=t@t -c commit.gpgsign=false "$@"
}

mkdir -p "$repo" "$fakebin" "$onlygit"
git -C "$repo" init -q
git init -q --bare "$origin"
g commit -q --allow-empty -m 'source tip'
source_sha=$(g rev-parse HEAD)
g config "url.$origin.insteadOf" "$origin_url"
g remote add origin "$origin_url"
g push -q origin HEAD:refs/heads/master
g commit -q --allow-empty -m 'release bump'
candidate_sha=$(g rev-parse HEAD)

# The fake gh records its arguments and prints FAKE_GH_OUT with FAKE_GH_RC.
cat >"$fakebin/gh" <<'EOF'
#!/bin/bash
printf '%s\n' "$*" >"$FAKE_GH_ARGS"
[ -n "$FAKE_GH_OUT" ] && printf '%s\n' "$FAKE_GH_OUT"
exit "$FAKE_GH_RC"
EOF
chmod +x "$fakebin/gh"
ln -s "$(command -v git)" "$onlygit/git"

# run <name> <want_rc> <gh_out> <gh_rc> [<path>] [<ref>] [script flags...]
# BASH_ENV is dropped because a host BASH_ENV can restore PATH.
run() {
	name=$1 want_rc=$2 gh_out=$3 gh_rc=$4 path=${5:-$fakebin:$PATH} ref=${6-origin/master}
	got_rc=0
	set -- "${@:7}" "$ref"
	: >"$tmpdir/args"
	(cd "$repo" && env -u BASH_ENV PATH="$path" GH_REPO=fork/gz-git FAKE_GH_ARGS="$tmpdir/args" \
		FAKE_GH_OUT="$gh_out" FAKE_GH_RC="$gh_rc" /bin/bash "$check_script" "$@") \
		>"$tmpdir/out" 2>&1 || got_rc=$?
	if [ "$got_rc" = "$want_rc" ]; then
		echo "ok   [$name]"
	else
		echo "FAIL [$name] want rc=$want_rc got rc=$got_rc: $(cat "$tmpdir/out")"
		failures=$((failures + 1))
	fi
}

run 'passed candidate run' 0 "$candidate_sha|completed|success|https://ci/1" 0
if grep -q -- "--repo github.com/example/gz-git --commit $candidate_sha --workflow CI --event push --limit 1 " "$tmpdir/args"; then
	echo "ok   [queries the exact candidate on origin despite GH_REPO]"
else
	echo "FAIL [queries the exact candidate on origin despite GH_REPO] args: $(cat "$tmpdir/args")"
	failures=$((failures + 1))
fi
run 'run in progress' 1 "$candidate_sha|in_progress||https://ci/2" 0
if grep -q 'is in_progress: https://ci/2' "$tmpdir/out"; then
	echo "ok   [in-progress message keeps the url]"
else
	echo "FAIL [in-progress message keeps the url] out: $(cat "$tmpdir/out")"
	failures=$((failures + 1))
fi
run 'failed run' 1 "$candidate_sha|completed|failure|https://ci/3" 0
run 'cancelled run' 1 "$candidate_sha|completed|cancelled|https://ci/4" 0
run 'baseline CI is not candidate evidence' 2 "$source_sha|completed|success|https://ci/5" 0
run 'no run' 1 '' 0
run 'query fails' 2 '' 1
run 'gh missing' 2 '' 0 "$onlygit"
run 'unknown ref' 2 "$candidate_sha|completed|success|https://ci/5" 0 "$fakebin:$PATH" origin/no-such-ref
run 'empty ref' 2 "$candidate_sha|completed|success|https://ci/6" 0 "$fakebin:$PATH" ''
run 'publication refuses unlanded candidate' 1 "$candidate_sha|completed|success|https://ci/7" 0 "$fakebin:$PATH" origin/master --publish
# Fetch on the receiver so Git updates its branch without refreshing the sender.
git --git-dir="$origin" fetch -q --no-tags "$repo" HEAD:refs/heads/master
remote_sha=$(git --git-dir="$origin" rev-parse refs/heads/master)
tracking_sha=$(g rev-parse refs/remotes/origin/master)
if [ "$remote_sha" != "$candidate_sha" ] || [ "$tracking_sha" != "$source_sha" ]; then
	echo "FAIL [stale target fixture] remote=$remote_sha tracking=$tracking_sha" >&2
	exit 1
fi
run 'stale target observation' 1 "$candidate_sha|completed|success|https://ci/8" 0
g fetch -q origin
run 'publication permits current target' 0 "$candidate_sha|completed|success|https://ci/9" 0 "$fakebin:$PATH" origin/master --publish
if grep -q -- "--branch master" "$tmpdir/args"; then
	echo "ok   [publication requires master CI]"
else
	echo "FAIL [publication requires master CI] args: $(cat "$tmpdir/args")"
	failures=$((failures + 1))
fi
g checkout -q --detach "$source_sha"
run 'candidate behind target' 1 "$source_sha|completed|success|https://ci/10" 0
g config --add remote.origin.url https://github.com/fork/gz-git.git
run 'ambiguous origin repository' 2 "$source_sha|completed|success|https://ci/11" 0
if (cd "$repo" && /bin/bash "$check_script") >/dev/null 2>&1; then
	echo "FAIL [no arguments] want rc=2 got rc=0"
	failures=$((failures + 1))
elif [ "$?" = 2 ]; then
	echo "ok   [no arguments]"
else
	echo "FAIL [no arguments] want rc=2"
	failures=$((failures + 1))
fi

if [ "$failures" -ne 0 ]; then
	echo "release CI check tests: $failures failed" >&2
	exit 1
fi
echo "release CI check tests passed"
