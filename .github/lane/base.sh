set -x
git checkout -q 4e2926a8e5beabeb4a62f357458963d70800f35c -- cmd internal providers server services config persist features docs || exit 1
rm -f cmd/cloudemu/delivery_test.go
go build -o /tmp/cloudemu ./cmd/cloudemu || exit 1
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -run 'TestErrorsGolden|TestServeWireErrors|TestGoldenStateRestores' ./cmd/cloudemu ./server/azure/monitor ./server/azure/cache ./server/azure/virtualmachines > /tmp/base.log 2>&1 || echo "tests exit $?"
grep -E -- '--- FAIL|^FAIL|missing|remove the Gap|differs|\.go:' /tmp/base.log | cut -c1-200 | head -40
grep -q 'pubsub/wire/topics: missing' /tmp/base.log || exit 1
grep -q 'F1 fixed here' /tmp/base.log || exit 1
[ "$(grep -c -- '--- FAIL: TestErrorsGolden' /tmp/base.log)" = 3 ] || exit 1
