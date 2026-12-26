#!/usr/bin/env bash
set -e
go build -o /tmp/cloudemu ./cmd/cloudemu
cd contrib/terraform
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -timeout 20m -run 'TestTerraformLifecycle/(gcp-servicenetworking|gcp-cloudasset)' -v ./... 2>&1 | tail -80
exit ${PIPESTATUS[0]}
