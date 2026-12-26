CLOUDEMU_RATCHET_BASE=6ffd6b4e26de69b1b6b2846fc30a84ab5c109e40 go test -count=1 ./internal/archguard/...
go test -count=1 ./persist -run TestGuard
go test -count=1 ./providers ./internal/coveragegen/... .
go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -run "TestServeStateRoundTrip//(aws|gcp|azure)" ./cmd/cloudemu
git checkout 6ffd6b4e26de69b1b6b2846fc30a84ab5c109e40 -- server/gcp/eventarc/operations.go server/gcp/eventarc/handler.go; ! go test -count=1 -run TestConcurrentTriggerCreateTwoServers ./server/gcp/eventarc
