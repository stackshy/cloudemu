go test -count=1 -skip TestErrorsGolden . ./server/aws ./server/azure ./server/gcp ./server/oci ./server/azure/monitor  ./server/aws/ec2 ./server/aws/ecs ./server/aws/elasticache ./server/aws/lambda ./server/aws/memorydb ./server/aws/rds ./server/aws/redshift ./server/azure/cache ./server/azure/containerinstances ./server/azure/cosmospostgresql ./server/azure/functions ./server/azure/mysqlflex ./server/azure/postgresflex ./server/azure/virtualmachines ./server/gcp/alloydb ./server/gcp/cloudfunctions ./server/gcp/cloudrun ./server/gcp/cloudsql ./server/gcp/compute ./server/gcp/memorystore ./server/oci/compute
GOFLAGS= go test -count=1 ./providers
go test -count=1 ./internal/archguard/... ./internal/interceptgen ./persist
go run ./internal/interceptgen && go run ./internal/clonegen && git diff --exit-code -- providers services server
go run ./internal/compatgen && git diff --exit-code -- docs/compat
