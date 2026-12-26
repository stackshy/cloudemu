go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v ./cmd/cloudemu -run 'TestServeWireErrors/aws/error/(sqs-throttled|dynamodb-unavailable)|TestCLI/CL1/sqs-throttled'
