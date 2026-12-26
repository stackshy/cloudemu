set -e
go run ./internal/clonegen
go run ./internal/interceptgen
go build ./...
go generate ./...
go test -count=1 ./internal/archguard -run TestGuardDriverMethodsOnlyGrow -update || true
git add -N .
echo "@@PATCH"
git diff --binary -- docs/coverage internal/archguard/testdata/driver_api.golden internal/clonegen | gzip -9 | base64 -w 200
echo "@@ENDPATCH"
go run ./internal/compatgen; echo "compatgen exit $?"
git status --short docs/compat
