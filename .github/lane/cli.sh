set -e
go run ./internal/clonegen; go run ./internal/interceptgen
go build -o /tmp/cloudemu ./cmd/cloudemu
which gcloud
CLOUDEMU_REQUIRE_TOOLS=gcloud CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v -run 'TestCLIRestart/gcloud|TestCLI/CL5' ./cmd/cloudemu
