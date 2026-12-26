set -uo pipefail
git worktree add -q /tmp/one 161890419afa314a7bcc231d720086f0f39db3a1 || exit 1
cd /tmp/one && go build ./... && go vet ./providers/azure/... ./server/azure/... ./services/... && go test -count=1 ./providers/azure ./providers/azure/insights ./providers/azure/insightscomponents ./server/azure/appinsights ./internal/archguard/... ./internal/interceptgen/... ./internal/clonegen/... ./internal/coveragegen/... && echo "UNIT 1 ALONE OK" || exit 1
cd "$GITHUB_WORKSPACE" || exit 1
set -uo pipefail
rc=0
go run ./internal/coveragegen || rc=1
go generate ./... || rc=1
go run ./internal/compatgen; c=$?; echo "compatgen exit $c"; [ $c = 0 ] || rc=1
git status --porcelain | grep -v '.github/' > /tmp/st || true
cat /tmp/st
if [ -s /tmp/st ]; then
  echo "generated files stale"; rc=1
  git diff > /tmp/d || true; head -c 20000 /tmp/d
  echo BEGINTAR
  { git diff --name-only --diff-filter=d; git ls-files --others --exclude-standard; } | grep -v '^.github/' | tar czf - -T - | base64 -w 200
  echo ENDTAR
fi
exit $rc
