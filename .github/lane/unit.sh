go test -count=1 ./services/serverless/... ./providers/aws/lambda ./server/aws/lambda ./server/aws ./server/serverkit ./server/kubernetes ./providers/kubernetes ./internal/archguard/... ./persist
go test -race -count=1 ./providers/aws/lambda ./providers/kubernetes ./server/kubernetes ./server/aws/lambda
