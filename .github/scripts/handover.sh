#!/usr/bin/env bash
# handover.sh   Asks one maintainer to review a pull request once CodeRabbit is done
# with it. handover.yml runs it after CI and on a timer.
# A maintainer who reviewed it already, also with comments only, keeps it. Otherwise it
# is the one who is asked, or the one with the fewest. Nobody is assigned: the pull
# request belongs to its author.
# CodeRabbit is done when it reviewed the newest commit and all its comments are
# resolved. The label then stops its reviews (.coderabbit.yaml). A maintainer can add
# the label by hand. To send a pull request back, remove the label: it then needs a new review of CodeRabbit, after a push or `@coderabbitai review`.
# One in the merge queue is skipped: GitHub calls it UNKNOWN, not MERGEABLE.
# With more than 100 checks, threads or removed labels it isn't handed over, only by hand.
# Needs REPO, and gh with a token that may write to pull requests. It never reads a
# title, a text or code of the contributor.
set -euo pipefail

label="human-review"
maintainers='["NitinKumar004","thzgajendra","Satyam-Trivedi-ZS","arunesh-j"]'

# shellcheck disable=SC2016 # the variables are those of GraphQL
query='query($owner:String!,$name:String!,$endCursor:String){repository(owner:$owner,name:$name){
  pullRequests(first:25,states:OPEN,baseRefName:"development",after:$endCursor){pageInfo{hasNextPage endCursor} nodes{
    number isDraft mergeable headRefOid author{login} labels(first:50){nodes{name}}
    reviewRequests(first:20){nodes{requestedReviewer{... on User{login}}}} reviews(last:100){nodes{author{login}}}
    latestOpinionatedReviews(first:20){nodes{state author{login}}}
    reviewThreads(first:100){pageInfo{hasNextPage} nodes{isResolved comments(first:1){nodes{author{login}}}}}
    timelineItems(last:100,itemTypes:[UNLABELED_EVENT]){pageInfo{hasPreviousPage} nodes{... on UnlabeledEvent{createdAt label{name}}}}
    commits(last:1){nodes{commit{statusCheckRollup{contexts(first:100){pageInfo{hasNextPage} nodes{
      ... on CheckRun{name conclusion summary startedAt checkSuite{app{slug} workflowRun{workflow{name}}}}}}}}}}}}}}'

# One line for each pull request to hand over, the oldest first: its number, its
# newest commit, its author, the maintainer, whether to ask for a review.
# shellcheck disable=SC2016 # the variables are those of jq
choose='
  def rollup: .commits.nodes[0].commit.statusCheckRollup.contexts;
  # Of a check that ran again only the newest run counts.
  def checks: [rollup | (.nodes // [])[] | select(.name)]
    | group_by([.checkSuite.app.slug, .checkSuite.workflowRun.workflow.name, .name]) | map(max_by(.startedAt // ""));
  def sent_back: [.timelineItems.nodes[] | select(.label.name == $label) | .createdAt] | max // "";
  def reviewed: sent_back as $since | (.timelineItems.pageInfo.hasPreviousPage | not) and any(checks[]; .checkSuite.app.slug == "coderabbitai"
    and ((.summary // "") | startswith("Result: Success - Review completed")) and (.startedAt // "") > $since);
  def answered: (.reviewThreads.pageInfo.hasNextPage | not)
    and all(.reviewThreads.nodes[]; .isResolved or .comments.nodes[0].author.login != "coderabbitai");
  def red: rollup.pageInfo.hasNextPage or any(checks[]; .conclusion | IN("FAILURE", "TIMED_OUT", "STARTUP_FAILURE"));
  def labeled: any(.labels.nodes[]; .name == $label);
  # The maintainers who review it: who did so last, then who is asked.
  def ours: (.author.login // "") as $author
    | [((.reviews, .latestOpinionatedReviews).nodes | reverse[] | .author.login), .reviewRequests.nodes[].requestedReviewer.login]
    | map(select(IN($people[]) and . != $author));
  def opinions: [.latestOpinionatedReviews.nodes[] | select(.author.login | IN($people[]))];

  [.[].data.repository.pullRequests.nodes[]] | sort_by(.number) as $all
  | (reduce ($all[] | ours[0] // empty) as $who ($people | map({(.): 0}) | add; .[$who] += 1)) as $load
  | reduce ($all[] | select((.isDraft | not) and (
      if labeled then ours == [] else reviewed and answered and (red | not) and .mergeable == "MERGEABLE" end))) as $pr
    ({load: $load, out: []};
      .load as $now | ($pr.author.login // "ghost") as $author
      | ($pr | opinions | map(select(.author.login != $author))) as $seen
      | (($pr | ours[0]) // ($people - [$author] | min_by($now[.]))) as $who
      | (if ($pr | ours) == [] then .load[$who] += 1 else . end)
      | .out += [[$pr.number, $pr.headRefOid, $author, $who, ($seen | any(.author.login == $who and .state == "APPROVED") | not)]])
  | .out[] | @tsv'

todo="$(gh api graphql --paginate -F owner="${REPO%/*}" -F name="${REPO#*/}" -f query="$query" |
  jq -rs --arg label "$label" --argjson people "$maintainers" "$choose")"

# The review request comes first and the label last: after a failure the next run does all
# steps again, with the same maintainer.
hand_over() { # <number> <commit> <author> <maintainer> <ask for a review>
  local pr="$1" head="$2" author="$3" who="$4" ask="$5" now

  now="$(gh api "repos/$REPO/pulls/$pr" --jq .head.sha)" || return 1
  if [ "$now" != "$head" ]; then
    echo "#$pr has a new commit, CodeRabbit reviews it first"
    return 0
  fi

  echo "#$pr of $author goes to $who"
  if [ "$ask" = true ]; then
    gh api "repos/$REPO/pulls/$pr/requested_reviewers" -f "reviewers[]=$who" --silent || return 1
  fi
  gh api "repos/$REPO/issues/$pr/comments" --silent -f body="CodeRabbit is done here. @$who reviews this pull request now, and CodeRabbit won't look at new commits. @$author, please fix what @$who asks for in this same branch." || return 1
  gh api "repos/$REPO/issues/$pr/labels" -f "labels[]=$label" --silent
}

failed=0
while IFS=$'\t' read -r number commit author who ask; do
  if [ -z "$number" ]; then continue; fi

  hand_over "$number" "$commit" "$author" "$who" "$ask" || {
    echo "::error::#$number is not handed over completely, the next run tries again"
    failed=1
  }
done <<<"$todo"
exit "$failed"
