set -e
go build -o /tmp/cloudemu ./cmd/cloudemu
export CLOUDEMU_BIN=/tmp/cloudemu CLOUDEMU_REQUIRE_TOOLS=kubectl,aws,curl
go test -count=1 -v ./cmd/cloudemu -run 'TestCLI$/CL2|TestCLIRestart/aws-lambda-layer' 2>&1 | grep -v '^=== ' | tail -80
test "${PIPESTATUS[0]}" = 0
go test -count=1 -v ./cmd/cloudemu -run 'TestStateRoundTrip.*/.*lambda/layer|TestServeEnforceAuth/.*lambda' 2>&1 | grep -E -- '--- |FAIL|gap|ok|_test.go' | tail -60
test "${PIPESTATUS[0]}" = 0
go test -count=1 -v ./cmd/cloudemu -run '.*/k8s/router' 2>&1 | grep -E -- '--- |FAIL|ok|_test.go' | tail -60
test "${PIPESTATUS[0]}" = 0
go test -count=1 -tags kubectl -v -run TestKubectl ./server/kubernetes 2>&1 | tail -20
test "${PIPESTATUS[0]}" = 0
