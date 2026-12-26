rc=0
s(){ echo "== $*"; "$@" > /tmp/o 2>&1; r=$?; [ $r = 0 ] || { rc=1; grep -E -B3 -A8 -e '--- FAIL|FAIL|panic' /tmp/o | tail -80 | cut -c1-300; }; echo "exit $r: $*"; }
s go test -count=1 ./services/servicequotas/... ./services/savingsplans/... ./services/cost/... ./providers/aws/servicequotas ./providers/aws/savingsplans ./providers/aws ./server/aws ./server/aws/servicequotas ./server/aws/savingsplans ./server/aws/costexplorer ./internal/coveragegen/... ./internal/interceptgen/... ./internal/clonegen/... .
s env CLOUDEMU_RATCHET_BASE=e1bead4e9 go test -count=1 ./internal/archguard/... ./persist ./providers ./cmd/cloudemu -run TestGuard
s go test -race -count=1 ./providers/aws/servicequotas ./providers/aws/savingsplans ./server/aws/servicequotas ./server/aws/savingsplans ./server/aws/costexplorer
exit $rc
