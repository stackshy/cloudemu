go build ./...
go vet ./server/aws/... ./internal/... ./cmd/...
go mod tidy && git diff --exit-code go.mod go.sum
cd contrib/server && go vet ./... && go mod tidy
cd contrib/realengine && go vet ./... && go mod tidy
cd contrib/terraform && go vet ./... && go mod tidy
cd contrib/dockerengine && go vet ./... && go mod tidy
git diff --exit-code -- contrib
golangci-lint run --timeout=9m --new-from-rev=e1bead4e9 ./server/aws/elasticache
