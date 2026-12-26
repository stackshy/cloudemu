set +e
go run ./internal/interceptgen || exit 1
rc=0
go vet ./... || rc=1
go test -count=1 ./services/iam/... ./providers/aws/sts ./providers/aws ./providers/aws/cloudwatch ./server/aws/sts ./server/wire/awsidentity ./server/aws/cloudwatch ./server/aws ./server/aws/eks ./server/serverkit || rc=1
go test -count=1 -run 'IPAM' . || rc=1
go test -race -count=1 ./providers/aws/sts ./server/wire/awsidentity ./providers/aws/cloudwatch || rc=1
go build -o /tmp/cloudemu ./cmd/cloudemu || rc=1
CLOUDEMU_REQUIRE_TOOLS=aws CLOUDEMU_BIN=/tmp/cloudemu go test -v -count=1 -run 'TestServeStateRoundTrip//aws/sts/session|TestCLIRestart/aws-assume-role' ./cmd/cloudemu || rc=1
go test -count=1 ./internal/archguard ./internal/coveragegen || rc=1
go test -count=1 -run TestGuard ./persist ./providers/aws || rc=1
exit $rc
