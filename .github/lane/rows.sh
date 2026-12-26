go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v -run 'TestServerState.*/.*/azure/(deployments/what-if|managedcassandra/invoke-command|async-operation)|TestState.*/.*/azure/(deployments/what-if|managedcassandra/invoke-command|async-operation)' ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v -run 'TestServeEnforceAuth/azure/auth|TestServeAPIVersion|TestCLIRestart/az-' ./cmd/cloudemu
