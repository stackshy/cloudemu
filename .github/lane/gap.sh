go test -count=1 -v ./server/azure/subscriptions . -run UnknownSubscriptionRejected
go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v ./cmd/cloudemu -run "TestServeScope/azure/scope/(unknown-subscription|subscription)$"
