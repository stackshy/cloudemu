go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -v -count=1 -run 'TestServeStateRoundTrip//aws/sqs' ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -v -count=1 -run 'TestServeScale/^J06$|TestServeListing' ./cmd/cloudemu
