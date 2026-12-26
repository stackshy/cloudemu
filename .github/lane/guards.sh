go test -count=1 ./internal/archguard/... ./internal/servetest/...
CLOUDEMU_RATCHET_BASE=671cd02fa go test -count=1 ./internal/archguard -run TestGuard
go test -count=1 ./persist -run TestGuard
test -z "$(gofmt -l internal contrib server/aws/kinesis)"
go run github.com/rhysd/actionlint/cmd/actionlint@v1.7.7
go test -count=1 -run TestSDKLiveSubscriptionOutlivesCooldown ./server/aws/kinesis
