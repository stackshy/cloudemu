go test -race -count=1 ./internal/lifecycle ./seed ./internal/interceptgen
go test -race -count=1 ./server/serverkit
