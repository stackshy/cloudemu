go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test ./cmd/cloudemu -run TestServeEnforceAuth/ -count=1
