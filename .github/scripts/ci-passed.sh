#!/usr/bin/env bash
# ci-passed.sh <owner/repo> <commit>   Ends green only when the required checks
# of ci.yml passed on the commit. A release runs it first, so it ships only
# what CI tested. It waits for checks that still run, up to CI_WAIT_SECONDS.
# Needs gh with a token that may read checks.
set -euo pipefail

repo="$1"
sha="$2"
deadline=$((SECONDS + ${CI_WAIT_SECONDS:-7200}))

while :; do
  # Oldest first, so the last line of a name is its newest run.
  runs="$(gh api --paginate "repos/$repo/commits/$sha/check-runs?per_page=100" \
    --jq '.check_runs[] | select(.app.slug == "github-actions") | [.started_at, .name, .status, .conclusion // "-"] | @tsv' | sort)"
  waiting=""

  for name in "Test" "Real-user (Docker)" "Contrib (terraform)"; do
    state="$(printf '%s\n' "$runs" | awk -F '\t' -v name="$name" '$2 == name { s = $3 " " $4 } END { print s }')"
    case "$state" in
      "completed success") ;;
      "completed "*)
        echo "::error::$name ended with ${state#completed } on $sha: a release ships only what CI tested"
        exit 1
        ;;
      *) waiting="$waiting $name (${state:-no run yet});" ;;
    esac
  done

  if [ -z "$waiting" ]; then
    echo "CI passed on $sha"
    exit 0
  fi

  if [ "$SECONDS" -ge "$deadline" ]; then
    echo "::error::no result on $sha for$waiting run ci.yml on this commit and start the release again"
    exit 1
  fi

  echo "waiting for$waiting"
  sleep "${CI_POLL_SECONDS:-60}"
done
