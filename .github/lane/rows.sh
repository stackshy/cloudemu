go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -v -count=1 -run 'TestServeScale/^J06$|TestServeListing' ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -v -count=3 -run 'TestServeScale/^J06$' ./cmd/cloudemu
go vet ./cmd/cloudemu
golangci-lint run --timeout=9m --new-from-rev=origin/arch/pr2 ./cmd/cloudemu
