go build ./...
go vet ./...
go test -race -count=1 ./server/aws/lambda ./server/wire
go test -count=1 ./internal/archguard/... ./persist -run TestGuard -skip TestGuardFormatBump
go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 ./cmd/cloudemu -run "TestServeWireErrors|TestCLI/CL[15]"
go run ./internal/compatgen
