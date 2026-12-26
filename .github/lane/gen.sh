set +e
go run ./internal/clonegen
go run ./internal/interceptgen
go run ./internal/coveragegen
echo "=== BUILD"; go build ./... 2>&1 | head -80
echo "=== VET"; go vet ./server/azure/... ./providers/azure/... ./cmd/cloudemu ./persist . 2>&1 | grep -v '^#' | head -80
echo "=== DIFF"; git add -A -N . ; git diff --binary HEAD -- '*_gen.go' docs/coverage | gzip -9 | base64 -w 120
echo "=== END"
git status --short | head -5
