go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -run "TestServeStateRoundTrip//aws" ./cmd/cloudemu
go test -count=1 . ./providers/aws/ec2 ./providers/aws/sns ./providers/aws/lambda ./providers/azure/eventgrid ./providers/gcp/pubsub
