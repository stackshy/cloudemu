go test -count=1 ./providers/gcp/cloudrun ./providers/gcp/cloudfunctions ./providers/gcp ./server/gcp/... ./services/cloudrun/... ./services/serverless/... ./compat/... . 2>&1 | grep -vE "no test files|^ok"
go test -race -count=1 ./providers/gcp/cloudrun ./providers/gcp/cloudfunctions ./server/gcp/cloudrun ./server/gcp/cloudfunctions
