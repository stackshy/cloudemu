set -uo pipefail
rc=0
go generate ./... || rc=1
go run ./internal/compatgen; c=$?; echo "compatgen exit $c"; [ $c = 0 ] || rc=1
git add -N . ; git status --porcelain
git diff | head -200
git diff --quiet || { echo "generated files stale"; rc=1; }
exit $rc
