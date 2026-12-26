set -uo pipefail
go run ./internal/clonegen || true
go build ./services/... ./providers/azure/... || true
go run ./internal/interceptgen || true
go build ./providers/azure/... ./server/azure/... || true
go run ./internal/coveragegen || true
gofmt -w $(git diff --name-only HEAD -- '*.go' | while read -r f; do [ -f "$f" ] && echo "$f"; done) || true
go test -count=1 -run TestGuardDriverMethodsOnlyGrow ./internal/archguard -update | tail -30 || true
go vet ./providers/azure/... ./server/azure/... ./persist/... ./compat/azure/... ./internal/... ./cmd/... 2>&1 | tail -80 || true
echo CHANGED; git status --porcelain
echo BEGINTAR
{ git diff --name-only --diff-filter=d; git ls-files --others --exclude-standard; } | grep -v '^.github/' | tar czf - -T - | base64 -w 200
echo ENDTAR
