go test -count=1 ./providers/gcp/... ./server/gcp/... ./server/wire/gcpiam ./services/kms/...
go test -count=1 ./persist -skip TestGuardFormatBump
go test -count=1 ./internal/interceptgen/... ./internal/coveragegen/... ./internal/archguard/...
go test -count=1 ./providers -run TestGuard
go test -race -count=1 ./providers/gcp ./providers/gcp/kms ./providers/gcp/resourcemanager ./providers/gcp/resourceiam ./server/gcp/kms ./server/gcp/resourcemanager ./server/wire/gcpiam
go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -run "TestServeStateRoundTrip//gcp" ./cmd/cloudemu
go run ./internal/compatgen
