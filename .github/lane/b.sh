set +e
echo "=== BUILD"; go build ./... 2>&1 | head -150
echo "=== VET"; go vet ./server/... ./providers/... ./services/... ./internal/... ./persist . 2>&1 | grep -v '^#' | head -100
