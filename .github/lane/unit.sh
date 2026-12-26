rc=0
go test -count=1 ./internal/snapshot/... ./internal/drivertest/... ./internal/servetest ./internal/clonegen/... ./providers/kubernetes/... ./providers/aws/s3 ./providers/aws/ecr ./providers/aws/kms ./providers/azure/blobstorage ./providers/gcp/gcs ./providers/oci/objectstorage ./server/serverkit ./server/aws/s3 ./server/aws/kms ./server/aws/ecr ./server/azure/blobstorage ./server/gcp/gcs ./server/oci/objectstorage ./persist || rc=1
CLOUDEMU_RATCHET_BASE=126bc1ac3 go test -count=1 ./internal/archguard/... || rc=1
go generate ./... || rc=1
go run ./internal/compatgen || rc=1
git status --short; test -z "$(git status --short -- '*.go' docs)" || rc=1
exit $rc
