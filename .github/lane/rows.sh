go test -count=1 ./server/aws ./server/aws/ec2 ./server/aws/s3
go test -count=1 ./internal/archguard/...
go test -count=1 ./persist -run TestGuard -skip TestGuardFormatBump
git worktree add /tmp/base 7028caa72 && cd /tmp/base && ! go test -count=1 ./persist -run TestGuardFormatBump
go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 ./cmd/cloudemu -run 'TestServeWireErrors/aws/|TestServeWireErrors/x1[67]/(s3|dynamodb|sns-query|lambda-restjson|cbor)/|TestServeInject/serve/inject-s3-throttled/'
