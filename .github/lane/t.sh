set +e
go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 ./cmd/cloudemu -v -run "TestServeWireErrors/gcp/|TestCLI/CL5" 2>&1 | grep -v "=== " | cut -c1-300 | head -100
go test -count=1 -v ./server/grpc/bigtableadmin -run TestErrorsInjected 2>&1 | grep -v "=== " | tail -30
true
