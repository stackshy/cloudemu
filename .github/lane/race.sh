go test -race -count=1 ./server/wire/awsrestxml ./server/wire/awscbor ./server/aws/cloudwatch ./server/aws/s3 ./server/aws/s3control ./server/aws/route53 ./server/aws/cloudfront ./server/aws/keyspaces
go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v ./cmd/cloudemu -run 'TestServeWireErrors|TestServeInject|TestCLI/CL[12]'
