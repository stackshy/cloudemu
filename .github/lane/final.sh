go build -o /tmp/cloudemu ./cmd/cloudemu
go build ./...
golangci-lint run --timeout=9m --new-from-rev=e1bead4e9 ./internal/pagination ./internal/drivertest ./providers/aws/s3 ./providers/azure/blobstorage ./providers/gcp/gcs ./providers/oci/objectstorage ./providers/aws/sqs ./server/oci/objectstorage ./server/azure/blobstorage ./server/gcp/gcs ./server/aws/elasticache ./cmd/cloudemu
CLOUDEMU_RATCHET_BASE=e1bead4e9 go test -count=1 ./internal/archguard/...
go test -count=1 ./persist -run TestGuard
go test -count=1 ./internal/pagination ./internal/drivertest/... ./providers/aws/s3 ./providers/aws/sqs ./providers/azure/blobstorage ./providers/gcp/gcs ./providers/oci/objectstorage ./server/oci/objectstorage ./server/aws/s3 ./server/aws/sqs ./server/aws/elasticache ./server/azure/blobstorage ./server/gcp/gcs
go test -race -count=1 -run 'TestListing|TestActiveSet|TestSDKCreateWithEarlyReply' ./providers/aws/s3 ./providers/azure/blobstorage ./providers/gcp/gcs ./providers/oci/objectstorage ./providers/aws/sqs ./server/aws/elasticache
CLOUDEMU_BIN=/tmp/cloudemu go test -v -count=1 -run 'TestServeScale/^J0[56]$|TestServeListing|TestServeStateRoundTrip/.*/aws/(sqs|s3)' ./cmd/cloudemu
go generate ./... && git diff --exit-code
go run ./internal/compatgen && git diff --exit-code
