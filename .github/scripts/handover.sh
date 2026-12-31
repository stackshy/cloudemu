#!/usr/bin/env bash
# handover.sh   Gives a pull request to one maintainer once CodeRabbit is done with
# it. handover.yml runs it every 15 minutes.
# CodeRabbit is done when it reviewed the newest commit and all its comments are
# resolved. The label then stops its reviews (.coderabbit.yaml). A maintainer can add
# the label by hand, and remove it to send the pull request back to CodeRabbit.
# Needs REPO, and gh with a token that may write to pull requests. It never reads a
# title, a text or code of the contributor.
set -euo pipefail

label="human-review"
maintainers='["NitinKumar004","thzgajendra","Satyam-Trivedi-ZS","arunesh-j"]'

# shellcheck disable=SC2016 # the variables are those of GraphQL
query='query($owner:String!,$name:String!,$endCursor:String){repository(owner:$owner,name:$name){
  pullRequests(first:25,states:OPEN,baseRefName:"development",after:$endCursor){pageInfo{hasNextPage endCursor} nodes{
    number isDraft mergeable author{login} labels(first:50){nodes{name}} assignees(first:10){nodes{login}}
    latestOpinionatedReviews(first:20){nodes{state author{login}}}
    reviewThreads(first:100){pageInfo{hasNextPage} nodes{isResolved comments(first:1){nodes{author{login}}}}}
    commits(last:1){nodes{commit{statusCheckRollup{contexts(first:100){nodes{
      ... on CheckRun{name conclusion summary checkSuite{app{slug}}}}}}}}}}}}}'

# One line for each pull request to hand over, the oldest first: its number, its
# author, the maintainer, whether to ask for a review.
# shellcheck disable=SC2016 # the variables are those of jq
choose='
  def nodes: .nodes // [];
  def checks: [.commits.nodes[0].commit.statusCheckRollup.contexts | nodes[] | select(.name)];
  def reviewed: any(checks[]; .checkSuite.app.slug == "coderabbitai" and ((.summary // "") | startswith("Result: Success - Review completed")));
  def answered: (.reviewThreads.pageInfo.hasNextPage | not)
    and all(.reviewThreads.nodes[]; .isResolved or .comments.nodes[0].author.login != "coderabbitai");
  def red: any(checks[]; .conclusion | IN("FAILURE", "TIMED_OUT", "STARTUP_FAILURE"));
  def labeled: any(.labels.nodes[]; .name == $label);
  def ours: [.assignees.nodes[].login | select(IN($people[]))];
  def opinions: [.latestOpinionatedReviews.nodes[] | select(.author.login | IN($people[]))];

  [.[].data.repository.pullRequests.nodes[]] | sort_by(.number) as $all
  | (reduce ($all[] | ours[]) as $who ($people | map({(.): 0}) | add; .[$who] += 1)) as $load
  | reduce ($all[] | select((.isDraft | not) and (
      if labeled then ours == [] else reviewed and answered and (red | not) and .mergeable == "MERGEABLE" end))) as $pr
    ({load: $load, out: []};
      .load as $now | ($pr.author.login // "ghost") as $author
      | ($pr | opinions | map(select(.author.login != $author))) as $seen
      | (($pr | ours[0]) // $seen[0].author.login // ($people - [$author] | min_by($now[.]))) as $who
      | (if ($pr | ours) == [] then .load[$who] += 1 else . end)
      | .out += [[$pr.number, $author, $who, ($seen | any(.author.login == $who and .state == "APPROVED") | not)]])
  | .out[] | @tsv'

todo="$(gh api graphql --paginate -F owner="${REPO%/*}" -F name="${REPO#*/}" -f query="$query" |
  jq -rs --arg label "$label" --argjson people "$maintainers" "$choose")"

while IFS=$'\t' read -r number author who ask; do
  if [ -z "$number" ]; then continue; fi

  echo "#$number of $author goes to $who"
  gh api "repos/$REPO/issues/$number/labels" -f "labels[]=$label" --silent
  gh api "repos/$REPO/issues/$number/assignees" -f "assignees[]=$who" --silent
  if [ "$ask" = true ]; then gh api "repos/$REPO/pulls/$number/requested_reviewers" -f "reviewers[]=$who" --silent; fi
  gh api "repos/$REPO/issues/$number/comments" --silent -f body="CodeRabbit is done here. @$who reviews this pull request now, and CodeRabbit won't look at new commits. @$author, please fix what @$who asks for in this same branch."
done <<<"$todo"
