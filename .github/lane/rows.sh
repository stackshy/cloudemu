go test -count=1 ./internal/archguard/... ./persist -run TestGuard
go test -count=1 ./internal/archguard -run TestErrorStatusThroughCodecFixtures
go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 ./cmd/cloudemu -run 'TestServeWireErrors/aws/|TestServeWireErrors/x1[67]/(s3|dynamodb|sns-query|lambda-restjson|cbor)/|TestServeInject/serve/inject-s3-throttled/'
