go test -count=1 -run TestErrorsInjected -v ./server/aws/s3 ./server/aws/cloudwatch
go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v ./cmd/cloudemu -run "TestServeWireErrors/aws/error/(s3-unavailable|cloudwatch-throttled)|TestCLI/CL1/s3-head-missing"
