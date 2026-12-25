#!/usr/bin/env bash
# Publishes the packages that build.mjs made. Safe to run again after a failure:
# versions that are already on npm are skipped.
#
#   contrib/npm/publish.sh dist [npm publish options]
set -euo pipefail

dist=$1
shift

# Prints the version on npm, or nothing if there is none.
published() {
  local result
  if result=$(npm view "$1" version 2>&1); then
    echo "$result"
  elif [[ $result != *E404* ]]; then
    echo "$result" >&2
    return 1
  fi
}

version=$(node -p 'require(require("path").resolve(process.argv[1])).version' "$dist/cloudemu/package.json")
latest=$(published cloudemu)

# `npm install cloudemu` gets the latest tag. A pre-release or a patch to an
# older line must not take it.
tag=latest
if [[ $version == *-* ]]; then
  tag=next
elif [ -n "$latest" ] && [ "$(printf '%s\n' "$latest" "$version" | sort -V | tail -1)" != "$version" ]; then
  tag=v${version%.*}
fi

# The cloudemu package goes last, once everything it depends on is there.
for dir in "$dist"/*-* "$dist/cloudemu"; do
  name=$(node -p 'require(require("path").resolve(process.argv[1])).name' "$dir/package.json")
  found=$(published "$name@$version")
  if [ -n "$found" ]; then
    echo "$name@$version is already published"
    continue
  fi
  (cd "$dir" && npm publish --access public --tag "$tag" "$@")
done
