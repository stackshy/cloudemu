set -e
git worktree add -q /tmp/gap eff4fa9dda687fc3c1e94ccf7b8443904bbc5e00
cd /tmp/gap
go build -o /tmp/cloudemu-gap ./cmd/cloudemu
rc=0
CLOUDEMU_BIN=/tmp/cloudemu-gap go test -count=1 -v -run 'TestServeStateRoundTrip/.*/aws/s3/multipart-upload|TestServeStateRoundTrip/.*/aws/ecr/layer-upload|TestServeStateRoundTrip/.*/aws/kms/import-token|TestServeStateRoundTrip/.*/azure/blob/staged-blocks|TestServeStateRoundTrip/.*/oci/objectstorage/multipart' ./cmd/cloudemu || rc=1
CLOUDEMU_BIN=/tmp/cloudemu-gap go test -count=1 -v -run 'TestCLIRestart/aws-s3-multipart|TestGuardStateRowsCoverSnapshotKeys' ./cmd/cloudemu || rc=1
go test -count=1 -v -run 'TestLibraryStateRoundTrip' ./persist || rc=1
exit $rc
