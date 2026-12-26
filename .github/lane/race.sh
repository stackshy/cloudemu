go test -race -count=1 ./features/intercept/... ./internal/interceptgen ./internal/driverscan ./providers/operations
go test -count=1 ./internal/archguard/...
go test -count=1 -run TestLibraryFeatures/library/long-running-method .
go test -count=1 ./providers/gcp
go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -run TestServeStateRoundTrip//gcp ./cmd/cloudemu
