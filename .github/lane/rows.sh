go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v ./cmd/cloudemu -run 'TestServeStateRoundTrip//gcp/(operation|servicenetworking|cloudasset)/'
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -timeout 25m ./cmd/cloudemu -run 'TestGoldenStateRestores|TestGuardStateRowsCoverSnapshotKeys'
docker build -t cloudemu:local .
CLOUDEMU_IMAGE=cloudemu:local CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -timeout 25m ./cmd/cloudemu -run 'TestServeStateRoundTrip//gcp/(operation|servicenetworking|cloudasset)/'
