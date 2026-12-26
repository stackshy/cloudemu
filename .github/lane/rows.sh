go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -run 'TestCLINet|TestCLICost|TestServeStateRoundTrip|TestServeWorkers' ./cmd/cloudemu
docker build -t cloudemu:local .
CLOUDEMU_IMAGE=cloudemu:local go test -count=1 -run 'TestCLINet|TestCLICost' ./cmd/cloudemu
go run ./internal/compatgen
