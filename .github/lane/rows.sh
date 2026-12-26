go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -v -count=1 -run "TestServeScale/^J06$|TestServeListing|TestServeStateRoundTrip/.*/aws/sqs" ./cmd/cloudemu
go build ./...
golangci-lint run --timeout=9m --new-from-rev=e1bead4e9 ./internal/pagination ./internal/drivertest ./providers/aws/s3 ./providers/azure/blobstorage ./providers/gcp/gcs ./providers/oci/objectstorage ./providers/aws/sqs ./server/oci/objectstorage ./server/azure/blobstorage ./server/gcp/gcs ./cmd/cloudemu
