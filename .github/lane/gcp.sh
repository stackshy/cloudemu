go test -count=1 ./providers/gcp/workflows ./providers/gcp/vpcaccess ./providers/gcp/managedkafka ./server/gcp ./server/gcp/lro ./server/gcp/managedkafka
go test -race -count=1 ./providers/operations ./providers/gcp/workflows ./providers/gcp/managedkafka ./server/gcp/lro
go test -count=1 ./providers/kubernetes ./features/... ./internal/archguard/...
go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -run TestGuardInjectReachesEveryListener ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -run TestServeWireErrors/x1[67]/k8s ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -run TestServeLatency/serve/latency-k8s ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -run ^TestCLI$/^CL2$ ./cmd/cloudemu
go test -count=1 ./persist
