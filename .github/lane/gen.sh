set -uo pipefail
go generate ./... || exit 1
go test -count=1 ./internal/archguard -run 'DriverAPI|Golden|Guard' 2>&1 | tail -30
grep -rn "update" internal/archguard/*_test.go | head -5
CLOUDEMU_X=1 go test -count=1 ./internal/archguard -update > /tmp/u.log 2>&1; tail -20 /tmp/u.log
git add -A . >/dev/null 2>&1
echo @@DIFF
git diff --cached HEAD -- services/synapse providers/azure/synapse/intercept_gen.go providers/azure/synapse/clone_gen.go docs/coverage internal/archguard internal/clonegen docs/services.md
git diff --cached --stat HEAD
