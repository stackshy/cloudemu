rc=0
R='TestServeStateRoundTrip//(k8s|openshift)/|TestServeStateRoundTrip//aws/eks/|TestRestoreInstallsClusterCA|TestDataPlaneIsARegularTarget'
go build -o /tmp/cloudemu ./cmd/cloudemu || exit 1
export CLOUDEMU_BIN=/tmp/cloudemu
go test -count=1 -v -run "$R" ./cmd/cloudemu || rc=1
go test -count=1 -v -run 'TestRestoreEmptyDataPlaneSection|TestGoldenStateRestores|TestGuardStateRowsCoverSnapshotKeys|TestK|TestLongRequests|TestServeLatency|TestServeRouter|TestRouter|TestLatency|Router/k8s' ./cmd/cloudemu || rc=1
(cd contrib/terraform && go test -count=1 -v -run 'TestTerraformLifecycle/^k8s-core$' ./...) || rc=1
unset CLOUDEMU_BIN
docker build -q -t cloudemu:ws1 . || exit 1
CLOUDEMU_IMAGE=cloudemu:ws1 go test -count=1 -v -run "$R" ./cmd/cloudemu || rc=1
exit $rc
