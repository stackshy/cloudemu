rc=0
go build ./... || rc=1
go vet ./... || rc=1
golangci-lint run --timeout=9m --new-from-rev=126bc1ac3 ./providers/azure ./providers/azure/{purview,recoveryservices,redisenterprise,signalr,sqlvirtualmachine,streamanalytics,webpubsub,virtualmachines}/... ./providers/azure/tagsatscope/... ./providers/azure/synapse/... ./server/azure ./server/azure/{purview,recoveryservices,redisenterprise,signalr,sqlvirtualmachine,streamanalytics,webpubsub,virtualmachines}/... ./server/azure/tags/... ./server/azure/synapse/... ./server/azure/resourcegraph/... ./services/{purview,recoveryservices,redisenterprise,signalr,sqlvirtualmachine,streamanalytics,webpubsub,tagsatscope,compute,synapse}/... ./cmd/cloudemu/... ./internal/servetest/... || rc=1
fm="$(gofmt -l providers/azure server/azure services cmd internal/archguard)"; echo "gofmt: $fm"; [ -z "$fm" ] || rc=1
exit $rc
