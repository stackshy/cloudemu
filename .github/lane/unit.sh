go test -count=1 ./internal/monitoring/... ./providers/aws/cloudwatch ./providers/azure/monitor ./providers/gcp/... ./server/gcp/... ./server/serverkit ./providers ./compat/gcp ./internal/archguard/... ./persist .
go test -race -count=1 ./internal/monitoring/... ./providers/azure/monitor ./providers/gcp/monitoring ./providers/aws/cloudwatch
go test -count=1 ./server/azure/monitor
