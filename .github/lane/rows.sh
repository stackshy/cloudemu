rc=0
go build -o /tmp/cloudemu ./cmd/cloudemu || exit 1
export CLOUDEMU_BIN=/tmp/cloudemu
go test -count=1 -v -run 'TestServeStateRoundTrip/.*/aws/s3/multipart-upload|TestServeStateRoundTrip/.*/aws/ecr/layer-upload|TestServeStateRoundTrip/.*/aws/kms/import-token|TestServeStateRoundTrip/.*/azure/blob/staged-blocks|TestServeStateRoundTrip/.*/oci/objectstorage/multipart|TestServeStateRoundTrip/.*/aws/eks/cluster\+configmap|TestServeStateRoundTrip/.*/k8s/' ./cmd/cloudemu || rc=1
go test -count=1 -v -run 'TestDataPlaneIsARegularTarget|TestRestoreEmptyDataPlaneSection|TestGoldenStateRestores|TestGuardStateRowsCoverSnapshotKeys|TestCLIRestart/aws-s3-multipart' ./cmd/cloudemu || rc=1
go test -count=1 -v -run 'TestK8sRestoreRoundTripThroughApp' ./server/serverkit || rc=1
go test -race -count=1 ./providers/aws/s3 ./providers/azure/blobstorage ./providers/gcp/gcs ./providers/oci/objectstorage || rc=1
exit $rc
