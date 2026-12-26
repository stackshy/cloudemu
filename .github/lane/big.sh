go test -count=1 -timeout=40m .
go test -count=1 -timeout=40m ./cmd/cloudemu ./server/serverkit ./providers
go test -count=1 -timeout=40m ./persist
