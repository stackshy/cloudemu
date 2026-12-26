go generate ./...
git diff --exit-code --stat
go run ./internal/compatgen
git diff --exit-code --stat
CLOUDEMU_RATCHET_BASE=c325a95d9fa0d1bdbdf7d6f67a34b2b9ab2e6c16 go test -count=1 ./internal/archguard
go test -count=1 -run 'TestGuard|TestGoldenState' ./persist ./providers ./cmd/cloudemu
go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -timeout=60m -run 'TestServeStateRoundTrip' ./cmd/cloudemu
CLOUDEMU_RATCHET_BASE=origin/development go test -count=1 ./internal/archguard
