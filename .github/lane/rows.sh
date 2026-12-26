go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_REQUIRE_TOOLS=aws CLOUDEMU_BIN=/tmp/cloudemu go test -v -count=1 -run 'TestServeStateRoundTrip//aws/sts/session|TestCLIRestart/aws-assume-role' ./cmd/cloudemu
go test -count=1 -run TestRoundTrip ./internal/servetest
go vet ./cmd/cloudemu ./internal/servetest
