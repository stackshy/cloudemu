go test -count=1 ./services/cloudbilling/... ./providers/gcp/cloudbilling ./server/gcp/cloudbilling ./providers/gcp ./server/gcp ./internal/interceptgen ./internal/clonegen ./internal/coveragegen
go test -count=1 ./internal/archguard/... 
go test -count=1 ./persist -run TestGuard
go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v -run "TestServeStateRoundTrip/gcp/cloudbilling|TestGuard" ./cmd/cloudemu
