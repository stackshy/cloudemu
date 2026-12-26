go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 ./cmd/cloudemu -run "TestServeStateRoundTrip//gcp/(filestore|operation)/(filestore|instance)"
