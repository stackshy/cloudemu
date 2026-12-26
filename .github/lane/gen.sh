go run ./internal/gcpenumgen
go build ./providers/... ./services/... ./server/...
go generate ./...
go test -count=1 ./internal/archguard -run TestGuard -update || true
go mod tidy
for m in contrib/*/go.mod; do (cd $(dirname $m) && go mod tidy); done
git add -A -N . ; git status --short | head -50
echo "@@PATCH"; git diff | gzip -9 | base64 -w 200; echo "@@PATCHEND"
