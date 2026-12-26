rc=0
go test -count=1 -timeout 25m ./providers/azure/... ./server/azure/... ./services/{compute,synapse}/... ./internal/coveragegen/... ./internal/interceptgen/... ./internal/clonegen/... ./internal/driverscan/... ./internal/servetest/runcheck || rc=1
go test -count=1 ./internal/archguard/... ./persist/... || rc=1
go test -race -count=1 ./providers/azure/synapse ./providers/azure/tagsatscope ./providers/azure/virtualmachines ./server/azure/tags || rc=1
git worktree add -q /tmp/base 126bc1ac3 && cd /tmp/base && echo "== BASE" && go test -count=1 ./internal/archguard ./persist ./server/azure/...
exit $rc
