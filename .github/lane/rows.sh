set +e
go vet ./cmd/cloudemu ./server/... ./internal/... && go build -o /tmp/cloudemu ./cmd/cloudemu
go test -count=1 ./server/wire -run TestGuardCodecCoversEveryCode -update
echo TARBEGIN; git ls-files -mo --exclude-standard | grep golden$ | tar czf - -T - | base64; echo TAREND
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 ./cmd/cloudemu -v -run "TestServeWireErrors|TestCLI/CL[15]|Inject" 2>&1 | grep -v "=== \|--- PASS" | cut -c1-400 | head -250
go test -count=1 ./internal/archguard/... ./server/aws/{apigateway,ecr,efs,kafka,mq,resourceexplorer2} ./server/gcp/gcs ./server/wire/... 2>&1 | grep -v "no test files" | tail -60
true
