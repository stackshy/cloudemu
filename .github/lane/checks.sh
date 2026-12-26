go test -count=1 ./internal/archguard/... ./internal/servetest/...
CLOUDEMU_RATCHET_BASE=671cd02fa go test -count=1 ./internal/archguard -run TestGuard
CLOUDEMU_RATCHET_BASE=HEAD go test -count=1 ./internal/archguard -run TestGuard
go test -count=1 ./persist -run TestGuard
go build ./...
go vet ./internal/... ./server/aws/kinesis
go test -count=1 ./server/aws/kinesis
test -z "$(gofmt -l internal contrib server/aws/kinesis)"
go run github.com/rhysd/actionlint/cmd/actionlint@v1.7.7 -shellcheck= 
golangci-lint run --timeout=9m --new-from-rev=671cd02fa ./internal/archguard/... ./internal/servetest/... ./server/aws/kinesis/...
for m in dockerengine realengine server testcontainers; do (cd contrib/$m && go vet $(go list ./...) && golangci-lint run --timeout=9m --new-from-rev=671cd02fa ./...); done
