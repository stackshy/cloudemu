go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v -run 'TestDataPlaneIsARegularTarget|TestGoldenStateRestores|TestRestoreEmptyDataPlaneSection' ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v -run 'TestServeStateRoundTrip//k8s/|TestServeStateRoundTrip//openshift/|TestServeStateRoundTrip//aws/eks/cluster\+configmap' ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v -run 'TestGuardStateRowsCoverSnapshotKeys|TestPersistRestorePolicy' ./cmd/cloudemu
