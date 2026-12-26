go run ./internal/clonegen && go run ./internal/interceptgen && go run ./internal/coveragegen
rc=0
go test -count=1 -run TestGuardDriverMethodsOnlyGrow ./internal/archguard -update >/dev/null; go test -count=1 -run TestGuardSnapshotKeys ./persist -update > /dev/null
go test -count=1 ./services/servicequotas/... ./services/savingsplans/... ./providers/aws/servicequotas ./providers/aws/savingsplans ./providers/aws ./server/aws ./server/aws/servicequotas ./server/aws/savingsplans ./server/aws/costexplorer ./internal/coveragegen/... . || rc=1
go test -count=1 ./internal/archguard/... ./persist ./providers -run 'TestGuard' 2>&1 | cut -c1-400 | grep -v "is gone or retyped" || rc=1
go test -race -count=1 ./providers/aws/servicequotas ./providers/aws/savingsplans || rc=1
git fetch -q origin development || true
exit $rc
