go test -race -count=1 -timeout 25m ./providers/azure/costmanagement ./providers/aws/cloudformation ./services/cloudformation/... ./server/azure/costmanagement ./server/azure/deployments ./server/aws/cloudformation
go test -count=1 -timeout 25m . -run 'Cost|WhatIf|CloudFormation|Stack'
go run ./internal/compatgen && git diff --exit-code docs/compat
