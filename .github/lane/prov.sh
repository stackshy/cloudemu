go test -count=1 ./providers/azure/... ./internal/containers
go test -count=1 -run TestAzure .
go vet . ./cmd/cloudemu ./seed ./persist
