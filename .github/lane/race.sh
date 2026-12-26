go test -race -count=1 ./features/intercept/... ./internal/interceptgen ./internal/driverscan ./providers/operations
golangci-lint run --timeout=9m --new-from-rev=e1bead4e9 ./config ./features/intercept/... ./internal/interceptgen ./internal/driverscan ./internal/archguard ./providers/gcp
go test -count=1 ./internal/archguard
