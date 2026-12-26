go test -race -count=1 ./internal/snapshot ./internal/lifecycle ./server/serverkit ./server/admin
go test -race -count=1 ./providers/aws/lambda ./providers/aws/sfn
