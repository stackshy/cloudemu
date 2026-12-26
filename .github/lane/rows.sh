set +e
go vet ./cmd/cloudemu && go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 ./cmd/cloudemu -v -run "TestServeWireErrors" 2>&1 | grep -v "=== \|--- PASS" | cut -c1-300 | head -250
go test -count=1 ./internal/archguard/... 2>&1 | tail -60
true
