set +e
rc=0
go test -count=1 ./services/iam/... ./providers/aws/sts ./providers/aws ./providers/aws/cloudwatch ./server/aws/sts ./server/wire/awsidentity ./server/aws/cloudwatch ./server/aws ./server/aws/eks ./server/aws/sqs ./server/serverkit ./compat/aws/... || rc=1
go test -count=1 -run 'IPAM' . || rc=1
go test -race -count=1 ./providers/aws/sts ./server/wire/awsidentity ./providers/aws/cloudwatch || rc=1
go build -o /tmp/cloudemu ./cmd/cloudemu || rc=1
CLOUDEMU_REQUIRE_TOOLS=aws CLOUDEMU_BIN=/tmp/cloudemu go test -v -count=1 -run 'TestServeStateRoundTrip//aws/sts/session|TestCLIRestart/aws-assume-role|TestServeEnforceAuth//aws' ./cmd/cloudemu || rc=1
go run ./internal/compatgen || rc=1
git status --short docs/compat
go test -count=1 -run TestRoundTrip ./internal/servetest || rc=1
# without the wiring the library test has to fail
sed -i '/p.CloudWatch.SetMetricSource/d;/^type ipamMetrics/i var _ = ipamMetrics{}' providers/aws/aws.go
go build ./providers/aws || rc=1
if go test -count=1 -run TestIPAMMetricsFromLibrary . ; then echo "NOT CAUGHT"; rc=1; else echo "caught as expected"; fi
exit $rc
