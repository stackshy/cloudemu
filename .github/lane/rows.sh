go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -run 'TestLongRequestsDoNotBlockSnapshot|TestPersist|TestServeStateRoundTrip|TestSnapshot|TestReset|TestGolden' ./cmd/cloudemu
go run ./internal/compatgen
test -z "$(git status --porcelain docs/compat)"
go generate ./... && test -z "$(git status --porcelain docs/coverage)"
