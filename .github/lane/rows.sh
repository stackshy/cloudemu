set +e
go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 ./cmd/cloudemu -v 2>&1 | grep -v "=== " > /tmp/rows.txt; rc=${PIPESTATUS[0]}
grep -E "TestServeWireErrors/(gcp|aws/error)|TestCLI/CL[15]|x16/lambda|^--- FAIL|    --- FAIL|--- SKIP|^(ok|FAIL)|^panic" /tmp/rows.txt | cut -c1-200 | head -150
grep -v "PASS\|SKIP" /tmp/rows.txt | grep -v "known gap" | cut -c1-300 | grep -v "\[WARN\]\|Falling back" | tail -60
go test -count=1 ./server/aws ./server/gcp ./server/grpc/... ./server/serverkit ./server/aws/s3 ./server/gcp/lro ./server/gcp/clouddns ./server/gcp/secretmanager . 2>&1 | tail -40; r2=${PIPESTATUS[0]}
exit $((rc+r2))
