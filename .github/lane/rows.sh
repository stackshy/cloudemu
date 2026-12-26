go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v -run 'TestServeStateRoundTrip/.*/azure/(deployments|managedcassandra|disks|resourcegroups|virtualmachines|vnet|async-operation|rg-delete-location)' ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v -run 'TestServeEnforceAuth/azure|TestServeAPIVersion' ./cmd/cloudemu
