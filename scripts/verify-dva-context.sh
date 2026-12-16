#!/usr/bin/env bash
set -euo pipefail

script_dir="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)"
repo_root="$(cd -- "${script_dir}/.." && pwd -P)"
cd "$repo_root"

for tool in dva ce; do
	if ! command -v "$tool" >/dev/null 2>&1; then
		printf 'required local tool not found: %s\n' "$tool" >&2
		exit 127
	fi
done

if manifest="$(dva manifest --json)"; then
	:
else
	status=$?
	printf 'DVA manifest generation failed (exit %s)\n' "$status" >&2
	exit "$status"
fi

printf '%s\n' "$manifest" | ce validate context "$repo_root" --dva-manifest - --strict --json
