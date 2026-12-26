set -e
go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -v -count=1 -run 'TestServeDelivery|TestServeMetrics|TestServeWorkers' ./cmd/cloudemu
# the gap commit on the code before the fix logs the gap and passes
git checkout -q 466ee0dc3 -- cmd/cloudemu providers
go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -v -count=1 -run 'TestServeDelivery/serve/eventgrid-publish' ./cmd/cloudemu | tee /tmp/gap.log
grep -q 'known gap I1' /tmp/gap.log
