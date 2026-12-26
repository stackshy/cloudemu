go vet ./cmd/cloudemu ./internal/servetest
go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v -run "TestServeStateRoundTrip/.*/gcp/(oauth|cloudbilling)" ./cmd/cloudemu
go test -count=1 -run "Plan|Shared|Sentinel|RoundTrip" ./internal/servetest
