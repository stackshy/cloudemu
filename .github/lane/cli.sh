go vet ./cmd/cloudemu
go build -o /tmp/cloudemu ./cmd/cloudemu
export CLOUDEMU_BIN=/tmp/cloudemu
CLOUDEMU_REQUIRE_TOOLS=aws go test -count=1 -timeout 25m -v ./cmd/cloudemu -run 'TestCLIRestart/(aws-savings-plan|aws-quota-request)'
test -z "$(gofmt -l cmd/cloudemu)"
