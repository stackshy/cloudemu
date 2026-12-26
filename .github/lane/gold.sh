go vet ./server/... ./providers/... ./cmd/cloudemu ./internal/archguard && echo VETOK
go test -count=1 ./server/wire -run TestGuardCodecCoversEveryCode -update
go test -count=1 -p 3 $(git ls-files 'server/**/testdata/errors.golden' | sed 's#/testdata/errors.golden##;s#^#./#') -run TestErrorsGolden -update 2>&1 | grep -v '^ok'
git diff --stat -- '*.golden' | tail -60
echo TARBEGIN; git ls-files -mo --exclude-standard | grep golden$ | tar czf - -T - | base64; echo TAREND
go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 ./cmd/cloudemu -v -run "TestServeWireErrors" 2>&1 | grep -v "=== \|--- PASS" | cut -c1-300 | head -150
go test -count=1 ./internal/archguard/... ./providers/gcp/gcs ./providers/aws/eks ./providers/aws/lambda ./server/grpc/... 2>&1 | tail -60
