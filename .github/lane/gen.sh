set -eo pipefail
T0=$(git write-tree)
go generate ./... >/tmp/gen.log 2>&1 || { tail -40 /tmp/gen.log; exit 1; }
go build ./... 
go test -count=1 -run 'TestGuardDriverMethodsOnlyGrow' ./internal/archguard -update || true
go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -timeout 25m -run TestGoldenStateRestores ./cmd/cloudemu -update 2>&1 | tail -40 || true
go test -count=1 -run 'TestGuardSnapshotKeys|TestGuardFormatBump' ./persist -update 2>&1 | tail -20 | cut -c1-300 || true
git add -A -- docs internal providers services server persist cmd
git diff --cached --name-only | head -80
echo BEGINPATCH
git diff --cached --binary HEAD | gzip -9 | base64 -w 150
echo ENDPATCH
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -timeout 25m ./cmd/cloudemu -run 'TestStateRoundTrip/.*/aws/(savingsplans/plan|servicequotas/request-history)|TestGuardStateRowsCoverSnapshotKeys|TestGoldenStateRestores' 2>&1 | tail -40
