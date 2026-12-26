go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v -run "TestServeStateRoundTrip/.*/gcp/(oauth|cloudbilling|gcs)" ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -run "TestGuard|TestServeEnforceAuth|TestStateGolden" ./cmd/cloudemu
