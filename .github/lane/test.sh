go vet ./server/azure ./server/azure/deployments ./providers/azure/...
go test -count=1 -run Operation ./providers/azure ./providers/azure/resourcegroups ./providers/azure/managedcassandra ./providers/azure/virtualmachines ./providers/azure/armdeployments
go test -count=1 -run TestGuardOperationMarkersHaveRecorder ./internal/archguard
go test -count=1 ./server/azure/kusto ./server/azure/deployments ./server/azure/resourcegroups
