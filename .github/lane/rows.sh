rc=0
go build -o /tmp/cloudemu ./cmd/cloudemu || exit 1
export CLOUDEMU_BIN=/tmp/cloudemu
go test -count=1 -v -run 'TestServeStateRoundTrip//(aws/s3/multipart-upload|azure/blob/staged-blocks|oci/objectstorage/multipart|aws/ecr/layer-upload|aws/kms/import-token|aws/eks/cluster\+configmap)' ./cmd/cloudemu || rc=1
go test -count=1 -v -run 'TestServeStateRoundTrip//k8s/' ./cmd/cloudemu || rc=1
go test -count=1 -v -run 'TestDataPlaneIsARegularTarget|TestRestoreEmptyDataPlaneSection|TestGuardStateRowsCoverSnapshotKeys|TestCLIRestart/aws-s3-multipart' ./cmd/cloudemu || rc=1
go test -count=1 -run '^TestGoldenStateRestores$' ./cmd/cloudemu -update || rc=1
go test -count=1 -run 'TestGuardFormatBump' ./persist -update || rc=1
go test -count=1 -run 'TestGuardSnapshotKeys' ./persist -update || rc=1
go test -count=1 ./persist || rc=1
echo B64BEGIN
tar czf - cmd/cloudemu/testdata/state_golden.json persist/testdata/format_keys.golden persist/testdata/snapshot_keys.golden | base64 -w 4000
echo B64END
(cd contrib/terraform && go test -count=1 -v -timeout 25m -run 'TestTerraformLifecycle/aws-kms-external|TestGuardEveryFixtureRuns' .) || rc=1
exit $rc
