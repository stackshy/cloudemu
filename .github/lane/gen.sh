go generate ./... || exit 1
go test -count=1 -run TestGuardDriverMethodsOnlyGrow ./internal/archguard -update || true
git add -N services providers docs internal
echo @@DIFF
git --no-pager diff --no-color | base64 -w 200
echo @@ENDDIFF
git --no-pager diff --stat
