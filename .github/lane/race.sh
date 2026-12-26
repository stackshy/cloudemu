set +e +o pipefail
t() { go test -count=1 "$@" > /tmp/r.log 2>&1 || { rc=1; }; grep -v 'no test files' /tmp/r.log | grep -E '^ok|FAIL|DATA RACE|panic|_test.go:' | cut -c1-300 | head -60; }
t -race -timeout=40m ./internal/lifecycle/... ./internal/outbound/... ./internal/snapshot/... ./internal/monitoring/... ./providers/operations/... ./providers/oci/monitoring ./providers/oci/objectstorage ./providers/azure/monitor ./providers/azure/eventgrid ./providers/azure/virtualmachines ./providers/azure/cosmosdb ./providers/gcp/monitoring ./providers/gcp/eventarc ./providers/gcp/firestore ./providers/gcp/cloudfunctions ./providers/gcp/pubsub ./providers/gcp/binaryauthorization ./providers/gcp/gke ./providers/gcp/spanner ./providers/gcp/clouddns ./providers/aws/ec2 ./providers/aws/rds ./providers/aws/lambda ./providers/aws/sns ./server/gcp/cloudfunctions ./features/...
t -race -timeout=40m ./server/serverkit
echo FLAKE; t -count=100 -timeout=40m -run 'TestPoolConcurrentUse' ./internal/lifecycle
t -count=100 -timeout=40m -run 'TestGuardRestoreHasNoSideEffects/engine-backed' ./persist
exit ${rc:-0}
