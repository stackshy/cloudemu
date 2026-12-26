rc=0
go build -o /tmp/cloudemu ./cmd/cloudemu || rc=1
export CLOUDEMU_BIN=/tmp/cloudemu
go test -count=1 -timeout 25m -v ./cmd/cloudemu -run 'TestServeScope/aws/savingsplans|TestStateRoundTrip/.*/aws/(savingsplans/plan|servicequotas/request-history)|TestGoldenStateRestores|TestGuardStateRowsCoverSnapshotKeys' > /tmp/rows.log 2>&1 || rc=1
grep -E '^ *--- |^(ok|FAIL|PASS)' /tmp/rows.log | tail -40; [ $rc = 0 ] || grep -vE '^=== ' /tmp/rows.log | tail -60 | cut -c1-400
CLOUDEMU_REQUIRE_TOOLS=aws go test -count=1 -timeout 25m -v ./cmd/cloudemu -run 'TestCLIRestart/(aws-savings-plan|aws-quota-request)' 2>&1 | tail -30; [ ${PIPESTATUS[0]} = 0 ] || rc=1
(cd contrib/terraform && go test -count=1 -timeout 25m -run 'TestTerraformLifecycle/aws-servicequotas|TestGuardEveryFixtureRuns' -v . 2>&1 | tail -60; exit ${PIPESTATUS[0]}) || rc=1
exit $rc
