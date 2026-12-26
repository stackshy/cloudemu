go test -race -count=1 ./internal/outbound/... ./providers/azure/eventgrid ./providers/azure/monitor ./providers/azure/blobstorage ./providers/gcp/monitoring ./providers/gcp/eventarc ./server/azure/eventgrid ./server/azure/monitor
go test -count=1 ./internal/archguard/... ./internal/interceptgen ./persist
