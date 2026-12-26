go test -count=1 . ./server ./server/serverkit ./server/gcp/... ./providers/gcp/... ./services/...
go test -count=1 -run "TestDeclaredRoutesMatchGolden|TestChoose|TestRoutingGolden|TestSharedPathCalls|TestGuardRoutesDeclared" ./server ./server/gcp ./server/gcp/sharedpath
go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -run "TestServeRouter/" ./cmd/cloudemu
go run ./internal/compatgen
go generate ./... && git diff --exit-code --stat
