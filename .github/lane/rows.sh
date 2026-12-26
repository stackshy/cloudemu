go vet ./cmd/cloudemu
go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -v -count=1 -run 'TestCLINet|TestServeWorkers/serve/k8s-ticks-independent' ./cmd/cloudemu
go test ./internal/archguard/... -run TestGuard -count=1
