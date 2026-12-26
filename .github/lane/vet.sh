go vet ./server/azure/... ./server/wire/azurearm ./providers/azure/... ./internal/archguard ./persist ./cmd/cloudemu ./compat/... .
go test ./server/azure/... ./server/wire/azurearm ./providers/azure/... ./compat/azure/... 2>&1 | grep -vE "^ok|no test files|AuthorizationFailed|InternalError|status: (403|500)|^        line" | head -300; test ${PIPESTATUS[0]} = 0
