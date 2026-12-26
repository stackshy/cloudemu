set -o pipefail
rc=0
go build -o /tmp/cloudemu ./cmd/cloudemu || exit 1
export CLOUDEMU_BIN=/tmp/cloudemu CLOUDEMU_REQUIRE_TOOLS=kubectl,aws,curl
run() {
  echo "### $*"
  go test -count=1 -v "$@" > /tmp/out.txt 2>&1 || { rc=1; grep -E 'FAIL|Error|_test.go|expect.go' /tmp/out.txt | tail -60; }
  grep -E -- '--- |known gap|^ok|^FAIL' /tmp/out.txt | tail -60
}
run ./cmd/cloudemu -run 'TestCLI$/CL2'
run ./cmd/cloudemu -run 'TestCLIRestart/aws-lambda-layer'
run ./cmd/cloudemu -run 'TestServeStateRoundTrip//aws/lambda/layer'
run ./cmd/cloudemu -run 'TestServeEnforceAuth/aws/auth/lambda'
run ./cmd/cloudemu -run 'TestServeRouter/k8s'
run -tags kubectl -run TestKubectl ./server/kubernetes
exit $rc
