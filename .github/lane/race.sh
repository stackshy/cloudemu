go test -race -count=1 ./providers/operations ./providers/gcp/workflows ./providers/gcp/managedkafka ./server/gcp/lro
go test -race -count=1 -run TestEngineIntercepted\|TestOperationLabels ./providers/kubernetes
go test -race -count=1 ./server/kubernetes
go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -run TestGoldenState ./cmd/cloudemu
