set +e +o pipefail
docker build -q -t cloudemu:ci .
docker build -q -f contrib/server/Dockerfile -t cloudemu-engines:ci .
export CLOUDEMU_IMAGE=cloudemu:ci CLOUDEMU_ENGINES_IMAGE=cloudemu-engines:ci CLOUDEMU_REQUIRE_TOOLS=docker CLOUDEMU_LEG=aws
go test -count=1 -timeout 30m -run 'TestServeStateRoundTrip|TestServeEnginesImage' ./cmd/cloudemu > /tmp/v.log 2>&1; c=$?
grep -E '^ *--- FAIL|^ok|^FAIL|roundtrip.go|servetest.go:[0-9]+: servetest' /tmp/v.log | cut -c1-300 | head -60
go test -count=1 -v -timeout 30m -run 'TestServeStateRoundTrip/volume|TestServeEnginesImage/state' ./cmd/cloudemu 2>&1 | grep -E '^ *--- ' | cut -c1-200 | head -50
exit $c
