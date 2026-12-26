go generate ./... || true
go vet ./services/... ./providers/gcp/... ./server/gcp/... ./server/wire/... ./persist ./cmd/... 2>&1 | head -80
go test -count=1 ./internal/archguard -run TestGuardDriverMethodsOnlyGrow -update 2>&1 | tail -5
rm -f .github/lane/x
git add -A docs internal providers services
echo "@@PATCH"
git diff --cached HEAD -- docs internal providers services | gzip -9 | base64 -w 180
echo "@@PATCHEND"
