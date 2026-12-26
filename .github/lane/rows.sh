set -e
go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -timeout 25m -skip 'TestServeWireErrors/x17/azure-arm/shape|TestGoldenStateRestores' ./cmd/cloudemu
go -C contrib/server test -v -count=1 -timeout 10m -run 'TestRestoredEngineResourcesAreReachable|TestEngineFunctionWorksAfterResetRewind|TestFailedRestoreKeepsEngineData' ./... | tee /tmp/contrib.log
if grep -q 'known gap' /tmp/contrib.log; then echo 'a gap is left'; exit 1; fi
grep -q -- '--- PASS: TestRestoredEngineResourcesAreReachable' /tmp/contrib.log
grep -q -- '--- PASS: TestEngineFunctionWorksAfterResetRewind' /tmp/contrib.log
