go run ./internal/interceptgen
go test -count=1 ./internal/interceptgen -run TestMarkersGolden -update
git diff
go build ./...
go test -count=1 ./internal/interceptgen ./features/intercept ./services/scope ./services/operations/... ./internal/idgen
