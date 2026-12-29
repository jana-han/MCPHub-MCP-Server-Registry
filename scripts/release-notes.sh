#!/usr/bin/env bash
# Prints the changelog section for a version, or fails if there is none.
# Usage: scripts/release-notes.sh 1.2.3
set -euo pipefail
notes=$(awk -v v="$1" '/^## /{on = ($2 == v); next} on' "$(dirname "$0")/../CHANGELOG.md")
if [ -z "${notes//[[:space:]]/}" ]; then
  echo "CHANGELOG.md has no notes under '## $1'" >&2
  exit 1
fi
echo "$notes"
