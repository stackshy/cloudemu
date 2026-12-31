#!/usr/bin/env bash
# welcome.sh <what>   Answers people who contribute. welcome.yml runs it.
#   pull-request   thank someone for their first pull request
#   merged         thank someone when their first pull request is merged
#   issue          thank someone for their first issue
#   take           give a free issue to the person who wrote /take
# Needs REPO, NUMBER and LOGIN, and gh with a token that may write comments.
# It never reads a title, a text or code of the contributor.
set -euo pipefail

site="https://github.com/$REPO"
starters="$site/labels/good%20first%20issue"
guide="$site/blob/development/CONTRIBUTING.md"
max_taken=3

say() { gh api "repos/$REPO/issues/$NUMBER/comments" -f body="$1" --silent; }

count() { gh api -X GET search/issues -f q="repo:$REPO $1" --jq .total_count; }

# The search may not know the newest one yet, so the first one counts as 0 or 1.
first() { [ "$(count "author:$LOGIN $1")" -le 1 ]; }

pull_request() {
  first "is:pr" || return 0
  say "Thanks for your first pull request to CloudEmu, @$LOGIN!

CodeRabbit writes a first review in a few minutes. Fix what it found, or answer under the comment if you think it is wrong. A maintainer starts the tests and reviews it after that. You can keep pushing to this branch in the meantime. If a check turns red, [When CI is red]($guide#when-ci-is-red) says what to do.

Questions? Just ask here. And if you like CloudEmu, a [star]($site) helps other people find it."
}

merged() {
  first "is:pr is:merged" || return 0
  say "Your first contribution to CloudEmu is merged. Thank you, @$LOGIN! It will be in the next release.

Would you like to do more? These [good first issues]($starters) are a good place to go on. And if you like CloudEmu, a [star]($site) helps other people find it."
}

issue() {
  first "is:issue" || return 0
  say "Thanks for your first issue, @$LOGIN! A maintainer will look at it.

If it is a bug, the command or code that shows it and the answer you expected help us most. Would you like to fix it yourself? Say so here, and have a look at the [guide]($guide)."
}

take() {
  local state owner taken now
  IFS=' ' read -r state owner <<<"$(gh api "repos/$REPO/issues/$NUMBER" --jq '"\(.state) \(.assignees[0].login // "")"')"

  if [ "$state" != open ] || [ "$owner" = "$LOGIN" ]; then return 0; fi

  if [ -n "$owner" ]; then
    say "@$LOGIN, $owner is already working on this one. The other [good first issues]($starters) may have something for you."
    return 0
  fi

  # The list of issues, not the search, which learns of an assignment too late.
  taken="$(gh api "repos/$REPO/issues?state=open&assignee=$LOGIN&per_page=100" --jq 'map(select(.pull_request | not)) | length')"
  if [ "$taken" -ge "$max_taken" ]; then
    say "@$LOGIN, you already have $taken open issues. Please finish one of them first, so there is something left for others."
    return 0
  fi

  # GitHub leaves out a person it can't assign and reports no error.
  now="$(gh api "repos/$REPO/issues/$NUMBER/assignees" -f "assignees[]=$LOGIN" --jq '[.assignees[].login] | join(" ")')"
  case " $now " in
    *" $LOGIN "*) say "It's yours, @$LOGIN. The [guide]($guide) shows how to start. If you don't find the time, tell us here, and someone else can take it." ;;
    *) say "@$LOGIN, I couldn't assign you. A maintainer will do it." ;;
  esac
}

case "${1:-}" in
  pull-request) pull_request ;;
  merged) merged ;;
  issue) issue ;;
  take) take ;;
  *) echo "usage: welcome.sh pull-request|merged|issue|take" >&2; exit 2 ;;
esac
