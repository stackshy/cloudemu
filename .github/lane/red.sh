set +e
rc=0
CLOUDEMU_RATCHET_BASE=7149aea5a go test -count=1 -skip 'TestGuardNoWriteThroughGet$|TestGuardStoredTypesHoldNoLock$' ./internal/archguard/... || rc=1
go test -count=1 -skip 'TestErrorsGolden$' ./server/azure/aks ./server/azure/aro || rc=1
go generate ./... || rc=1
go run ./internal/compatgen || rc=1
git status --short; test -z "$(git status --short -- '*.go' docs)" || rc=1
echo "result of the lane's own checks: $rc"
exit $rc
