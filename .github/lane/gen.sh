set +e
go generate ./... > /tmp/g.log 2>&1; echo "generate exit $?"; tail -5 /tmp/g.log
go build ./... > /tmp/b.log 2>&1; echo "build exit $?"; head -60 /tmp/b.log
go vet ./services/... ./providers/... ./server/... ./persist ./cmd/... ./internal/... . > /tmp/v.log 2>&1; echo "vet exit $?"; head -80 /tmp/v.log
go test -count=1 ./internal/archguard -run TestGuardDriverMethodsOnlyGrow -update > /tmp/u.log 2>&1; echo "update exit $?"; tail -5 /tmp/u.log
git add docs internal providers services
echo "@@PATCH"
git diff --cached HEAD -- docs internal providers services | gzip -9 | base64 -w 180
echo "@@PATCHEND"
