set +e
go run ./internal/clonegen; go run ./internal/interceptgen; go run ./internal/coveragegen
echo "=== BUILD"; go build ./... 2>&1 | head -200
echo "=== VET"; go vet ./server/... ./providers/... ./services/... ./internal/... ./persist . 2>&1 | grep -v '^#' | head -100
