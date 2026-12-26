go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -v -count=1 -run 'TestServeScale/^J06$|TestServeListing' ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -v -count=3 -run 'TestServeScale/^J06$' ./cmd/cloudemu
go test -count=1 -run TestGuard ./internal/archguard/... ./internal/servetest
go vet ./cmd/cloudemu
golangci-lint run --timeout=9m --new-from-rev=e1bead4e9 ./cmd/cloudemu
