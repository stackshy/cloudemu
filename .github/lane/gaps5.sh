go vet ./cmd/cloudemu
go test -count=1 -v ./server/aws/lambda -run TestErrorsInjected
go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 ./cmd/cloudemu -v -run "TestServeWireErrors/aws/error/(lambda|ecr)|TestCLI/CL1/"
