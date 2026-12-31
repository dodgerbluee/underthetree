#!/usr/bin/env bash
# Prints the version this build will be released as: VERSION, or the next patch
# after the newest release when VERSION has already been released.
# Reads release tags on standard input, as `v1.2.3` or `git ls-remote --tags --refs` lines.
set -euo pipefail
wanted=$(tr -d '[:space:]' < "$(dirname "$0")/../VERSION")
semver='^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$'
[[ "$wanted" =~ $semver ]] || { echo "VERSION must look like 1.2.3, not '$wanted'" >&2; exit 1; }
newest=$({ sed -nE 's#^(.*refs/tags/)?v([0-9]+\.[0-9]+\.[0-9]+)$#\2#p' || true; } | sort -t. -k1,1n -k2,2n -k3,3n | tail -n 1)
if [[ -n "$newest" && "$(printf '%s\n' "$wanted" "$newest" | sort -t. -k1,1n -k2,2n -k3,3n | tail -n 1)" == "$newest" ]]; then
  IFS=. read -r major minor patch <<< "$newest"
  wanted="$major.$minor.$((patch + 1))"
fi
echo "$wanted"
