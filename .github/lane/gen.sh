go generate ./...
go run ./internal/compatgen
git diff --exit-code
go test -count=1 ./persist -run TestGuard || true
go test -race -count=1 ./providers/gcp/cloudrun ./providers/gcp/cloudfunctions ./server/gcp/cloudrun ./server/gcp/cloudfunctions
