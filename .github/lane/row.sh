go vet ./cmd/cloudemu
go build -race -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v -run "TestServeWorkers/^azure" ./cmd/cloudemu
