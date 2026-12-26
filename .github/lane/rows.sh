go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -timeout 25m -run TestServeStateRoundTrip//gcp/operation ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -timeout 25m -run TestServeStateRoundTrip//oci ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -run TestGoldenState ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -run TestGuardInjectReachesEveryListener ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -run TestServeWireErrors/x1[67]/k8s ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -run TestServeLatency/serve/latency-k8s ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -run ^TestCLI$/^CL2$ ./cmd/cloudemu
