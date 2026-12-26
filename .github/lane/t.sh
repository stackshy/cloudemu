set -e
go vet ./cmd/cloudemu
go build -o ./.p15a-bin ./cmd/cloudemu
trap 'rm -f ./.p15a-bin' EXIT
CLOUDEMU_BIN=$PWD/.p15a-bin go test -count=1 -v -run 'TestServeStateRoundTrip//k8s/cluster-ca/|TestRestoreInstallsClusterCA' ./cmd/cloudemu 2>&1 | grep -E '^ok|FAIL|---|known gap|_test.go|x509|rror' | cut -c1-400 | head -120
