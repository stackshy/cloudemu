go vet ./cmd/cloudemu ./server/gcp/gcs ./server/gcp/compute ./server/grpc/...
go test -count=1 -v ./server/gcp/gcs ./server/gcp/compute ./server/grpc/bigtableadmin -run TestErrorsInjected
go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 ./cmd/cloudemu -v -run "TestServeWireErrors/(aws/error/(lambda|ecr)|gcp/|x16/lambda|x1[67]/gcp)"
