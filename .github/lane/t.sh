go vet ./server/azure/synapse ./cmd/cloudemu
go test -count=1 -v ./server/azure/synapse -run 'SQLPoolSettings|ManagedIdentitySQL'
