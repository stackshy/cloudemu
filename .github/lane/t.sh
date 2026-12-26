go build -o /tmp/cloudemu ./cmd/cloudemu
go test -count=1 -v ./server/azure/synapse
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v -run 'TestServeStateRoundTrip//azure/synapse' ./cmd/cloudemu
go test -count=1 ./internal/archguard/... ./internal/servetest/...
