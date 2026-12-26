go vet ./server/azure/blobstorage ./server/gcp/gcs ./server/oci/objectstorage
go test -count=1 ./internal/pagination ./internal/drivertest/... ./providers/aws/s3 ./providers/aws/sqs ./providers/azure/blobstorage ./providers/gcp/gcs ./providers/oci/objectstorage ./server/oci/objectstorage ./server/aws/s3 ./server/aws/sqs ./server/azure/blobstorage ./server/gcp/gcs
go test -race -count=1 -run "TestListing|TestActiveSet" ./providers/aws/s3 ./providers/azure/blobstorage ./providers/gcp/gcs ./providers/oci/objectstorage ./providers/aws/sqs
go test -count=1 ./internal/archguard/... ./persist -run TestGuard
git worktree add /tmp/base e1bead4e9 && cd /tmp/base && go test -count=1 ./persist ./internal/archguard/... -run TestGuard
