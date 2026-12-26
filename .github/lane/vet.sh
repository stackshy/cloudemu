go vet ./server/azure/... ./server/wire/azurearm ./providers/azure/... ./internal/archguard ./persist ./cmd/cloudemu ./compat/... .
go test ./server/azure/... ./server/wire/azurearm ./providers/azure/... 2>&1 | grep -vE "^ok|no test files" | head -400; test ${PIPESTATUS[0]} = 0
