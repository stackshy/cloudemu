go test ./server ./server/azure/... ./server/wire/... ./compat/azure/... ./internal/archguard/... ./persist
go test -race ./server ./server/aws ./server/azure ./server/gcp
