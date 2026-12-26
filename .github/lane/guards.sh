CLOUDEMU_RATCHET_BASE=4552bab0b786be07fd7ef5c1190feb8c0fae7277 go test -count=1 ./internal/archguard/...
go test -count=1 ./persist -run TestGuard
go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -run "TestGuard" ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v -run "TestServeStateRoundTrip//gcp/clouddns/change" ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v -run "TestServeStateRoundTrip//gcp/operation/(gke|spanner|bigtable-grpc)" ./cmd/cloudemu
git worktree add -q /tmp/base 4552bab0b786be07fd7ef5c1190feb8c0fae7277 && cp cmd/cloudemu/state_roundtrip_gcp_test.go /tmp/base/cmd/cloudemu/ && cd /tmp/base && go build -o /tmp/cloudemu-base ./cmd/cloudemu && (CLOUDEMU_BIN=/tmp/cloudemu-base go test -count=1 -v -run "TestServeStateRoundTrip//gcp/(clouddns/change|operation/spanner|operation/bigtable-grpc)" ./cmd/cloudemu || true) | grep -E -A3 "^ *--- "
git add -A && go generate ./... && git diff --exit-code
go run ./internal/compatgen && git diff --exit-code
