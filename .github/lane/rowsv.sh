go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v -timeout 25m -run TestServeStateRoundTrip//gcp/operation ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v -run TestServeWireErrors/x1[67]/k8s ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v -run TestServeLatency/serve/latency-k8s ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v -run ^TestCLI$/^CL2$ ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v -run TestGuardInjectReachesEveryListener ./cmd/cloudemu
go test -count=1 ./providers/kubernetes ./server/kubernetes ./providers/oci/...
