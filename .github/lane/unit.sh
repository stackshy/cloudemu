go test -count=1 ./internal/archguard/... ./persist
go test -count=1 ./providers/operations ./services/operations/... ./server ./server/gcp/... ./server/wire/... ./internal/... ./providers/gcp
go test -count=1 -run "Operation|LongRunning|Library" .
