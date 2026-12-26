rc=0
go test -count=1 ./config ./internal/snapshot/... ./internal/k8spki ./internal/servetest ./providers/kubernetes/... ./providers/aws/eks ./providers/azure/aks ./providers/azure/aro ./providers/openshift/... ./providers/gcp/gke ./server/aws/eks ./server/azure/aro ./server/gcp/gke ./server/openshift/... ./server/kubernetes/... ./server/serverkit ./persist || rc=1
go test -count=1 -skip 'TestErrorsGolden$' ./server/azure/aks || rc=1
CLOUDEMU_RATCHET_BASE=7149aea5a go test -count=1 -skip 'TestGuardNoWriteThroughGet$|TestGuardStoredTypesHoldNoLock$' ./internal/archguard/... || rc=1
go generate ./... || rc=1
go run ./internal/compatgen || rc=1
git status --short; test -z "$(git status --short -- '*.go' docs)" || rc=1
echo "== red at the base 7149aea5a too (expected to fail in both)"
git worktree add -q /tmp/base 7149aea5a
for d in "$PWD" /tmp/base; do echo "-- $d"; (cd $d; go test -count=1 -run 'TestGuardNoWriteThroughGet$|TestGuardStoredTypesHoldNoLock$' ./internal/archguard; go test -count=1 -run 'TestErrorsGolden$' ./server/azure/aks); done
exit $rc
