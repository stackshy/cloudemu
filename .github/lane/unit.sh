go vet ./providers/azure/... ./server/azure/vnet ./server/azure/loadbalancer ./server/azure ./server/azure/virtualmachines
go test -count=1 ./services/networking/... ./services/loadbalancer/... ./providers/azure/vnet ./providers/azure/loadbalancer ./providers/azure ./server/azure/vnet ./server/azure/loadbalancer ./server/azure/privatedns ./server/azure/virtualmachines ./server/azure ./providers
go test -count=1 -run "FromLibrary$|LoadBalancer|Azure" .
test -z "$(gofmt -l providers/azure server/azure services cloudemu_test.go)"
