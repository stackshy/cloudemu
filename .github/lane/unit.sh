go test -count=1 -timeout 25m ./internal/coveragegen ./services/cloudformation/... ./services/cost/... ./services/armdeployments/... ./services/resourcediscovery ./providers/aws/cloudformation ./providers/azure/... ./server/aws/cloudformation ./server/aws
go test -count=1 -timeout 25m ./server/azure/...
go test -count=1 -timeout 25m . ./persist -run 'CloudFormation|Stack|Cost|Template|WhatIf|LibraryOperations|Format|Golden|Complete'
go test -race -count=1 -timeout 25m ./providers/azure/armdeployments ./providers/azure/costmanagement ./providers/aws/cloudformation ./services/armdeployments/... ./services/cloudformation/... ./server/azure/deployments ./server/azure/costmanagement ./server/aws/cloudformation
