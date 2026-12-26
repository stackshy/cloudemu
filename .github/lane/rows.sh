set -e
sed -i '/fxamacker\/cbor\/v2"$/d' cmd/cloudemu/wire_errors_test.go
go vet ./cmd/cloudemu
go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v -run 'TestServeLatency|TestServeWorkers|TestServeChaos|TestServeInject|TestGuardInjectReachesEveryListener' ./cmd/cloudemu
docker build -q -t cloudemu:local .
CLOUDEMU_IMAGE=cloudemu:local go test -count=1 -v -run 'TestServeLatency' ./cmd/cloudemu
