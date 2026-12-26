set -e
go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -timeout 25m -skip 'TestServeWireErrors/x17/azure-arm/shape|TestGoldenStateRestores' ./cmd/cloudemu
go -C contrib/server test -v -count=1 -timeout 10m -run 'TestRestoredEngineResourcesAreReachable|TestEngineFunctionWorksAfterResetRewind|TestFailedRestoreKeepsEngineData' ./... | tee /tmp/contrib.log
if grep -q 'known gap' /tmp/contrib.log; then echo 'a gap is left'; exit 1; fi
grep -q -- '--- PASS: TestRestoredEngineResourcesAreReachable' /tmp/contrib.log
grep -q -- '--- PASS: TestEngineFunctionWorksAfterResetRewind' /tmp/contrib.log
# the four tests that are red here are red on the base commit too, with the same message
git checkout -q 4e2926a8e5beabeb4a62f357458963d70800f35c -- cmd internal providers server services config persist features docs
git status --short | grep '^A' | cut -c4- | xargs -r rm -f
go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -run 'TestErrorsGolden|TestServeWireErrors/x17/azure-arm/shape|TestGoldenStateRestores' ./cmd/cloudemu ./server/azure/monitor ./server/azure/cache ./server/azure/virtualmachines > /tmp/base.log 2>&1 && { echo 'green at base'; exit 1; }
grep -E '^ *--- FAIL|^FAIL|missing|remove the Gap|differs' /tmp/base.log
grep -q 'pubsub/wire/topics: missing' /tmp/base.log
grep -q 'F1 fixed here' /tmp/base.log
[ "$(grep -c -- '--- FAIL: TestErrorsGolden' /tmp/base.log)" = 3 ]
