go test -count=1 . ./server ./server/serverkit ./server/gcp/... ./providers/gcp/... ./services/...
go test -count=1 -v -run "TestDeclaredRoutesMatchGolden|TestChoose|TestRoutingGolden|TestSharedPathCalls|TestGuardEveryDriverCallIsIntercepted|TestGuardRoutesDeclared" ./server ./server/gcp ./server/gcp/sharedpath ./providers
go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -run "TestServeRouter/" ./cmd/cloudemu
go run ./internal/compatgen
go generate ./... && git diff --exit-code --stat
