go test -race -count=1 -run 'TestTakeCapture|TestBusyWriter|TestSnapshotIsOneInstant|TestFreezeWatchdog|TestLongSkip|TestOnRequest|TestFlusher' ./server/serverkit
go test -race -count=1 -run TestFreeze ./internal/memstore ./persist
go test -race -count=1 -run TestFrozenViewIsolatedFromWrites ./providers/aws/dynamodb ./providers/aws/s3 ./providers/aws/sqs ./providers/aws/cloudwatch ./providers/aws/cloudwatchlogs ./providers/aws/kinesis ./providers/aws/ec2 ./providers/aws/iam ./providers/aws/lambda ./providers/aws/ecr ./providers/azure/blobstorage ./providers/azure/cosmosdb ./providers/azure/monitor ./providers/azure/servicebus ./providers/azure/resourcegroups ./providers/gcp/gcs ./providers/gcp/firestore ./providers/gcp/monitoring ./providers/gcp/pubsub ./providers/gcp/compute ./providers/oci/objectstorage ./providers/kubernetes  
go test -race -count=1 ./providers/kubernetes ./providers/aws/s3 ./providers/aws/dynamodb ./internal/monitoring/metricstore
go test -count=1 -run ^$ -bench BenchmarkPauseDuration -benchtime 1000x ./server/serverkit
go build -race -o /tmp/cloudemu-race ./cmd/cloudemu
CLOUDEMU_HEAVY=1 CLOUDEMU_SERVE_RACE=1 CLOUDEMU_BIN=/tmp/cloudemu-race go test -v -count=1 -timeout 20m -run TestCaptureUnderLoadRace ./cmd/cloudemu
