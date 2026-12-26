set -e
go build ./services/... ./providers/... ./server/... ./cmd/...
go generate ./...
go test -count=1 ./internal/archguard -run 'DriverAPI' -update || true
git status --short
echo PATCH-BEGIN
git diff | base64 -w0
echo
echo PATCH-END
