#!/usr/bin/env bash
# Fast checks use the index for commit and the checkout for edit/push feedback.
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"
mode=${1:?expected commit or dev}
case "$mode" in
  commit)
    tree=$(git write-tree)
    if git diff --cached --quiet --exit-code; then
      echo "Stage changes before checking a commit" >&2
      exit 1
    else
      rc=$?
      [ "$rc" -eq 1 ] || exit "$rc"
    fi
    diff=(--cached)
    ;;
  dev)
    base=$(git rev-parse --verify --end-of-options "${VERIFY_BASE:?missing base}^{commit}")
    diff=("$base")
    ;;
  *) exit 2 ;;
esac
git diff --check "${diff[@]}" --
files=$(mktemp)
trap 'rm -f "$files"' EXIT
git diff "${diff[@]}" --no-renames --diff-filter=AMT --name-only -z -- '*.go' >"$files"
if [ "$mode" = dev ]; then
  git ls-files --others --exclude-standard -z -- '*.go' >>"$files"
fi
while IFS= read -r -d '' path; do
  if [ "$mode" = commit ]; then
    changed=$(git cat-file blob "$tree:$path" | gofmt -l)
  else
    [ -f "$path" ] && [ ! -L "$path" ] || exit 1
    changed=$(gofmt -l <"$path")
  fi
  if [ -n "$changed" ]; then
    printf 'gofmt required: %s\n' "$path" >&2
    exit 1
  fi
done <"$files"
if [ "$mode" = commit ]; then
  [ "$tree" = "$(git write-tree)" ] || { echo "index changed during verification" >&2; exit 1; }
else
  GOWORK=off go build -o /dev/null ./cmd/gz-git
fi
