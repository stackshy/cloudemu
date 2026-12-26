go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v -run 'TestServeStateRoundTrip/.*/azure/(deployments/what-if|managedcassandra/invoke-command|async-operation|rg-delete-location)' ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v -run 'TestServeEnforceAuth/azure/auth|TestServeAPIVersion|TestCLIRestart/az-' ./cmd/cloudemu
