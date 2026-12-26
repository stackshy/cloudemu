export CLOUDEMU_LEG=gcp
docker build -q -t cloudemu:ci .
export CLOUDEMU_IMAGE=cloudemu:ci CLOUDEMU_REQUIRE_TOOLS=docker
go test -count=1 -timeout 30m -run 'TestServeStateRoundTrip' ./cmd/cloudemu 2>&1 | grep -v SDK | cut -c1-600 | tail -80
export CLOUDEMU_LEG=aws
go test -count=1 -timeout 30m -run 'TestServeStateRoundTrip' ./cmd/cloudemu 2>&1 | grep -v SDK | cut -c1-600 | tail -80
