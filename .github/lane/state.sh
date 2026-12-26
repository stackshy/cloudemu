go test -count=1 -timeout=40m ./persist
go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -timeout=60m -run '^TestServeStateRoundTrip$|^TestGoldenStateRestores$|^TestGuard' ./cmd/cloudemu
CLOUDEMU_RATCHET_BASE=44590f3697e450b994ab2d81f9379e85f7b1bfb4 go test -count=1 -timeout=40m ./internal/archguard/...
