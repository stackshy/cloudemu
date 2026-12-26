set -o pipefail
go generate ./... >/tmp/gen.log 2>&1 || { tail -40 /tmp/gen.log; exit 1; }
go vet ./services/savingsplans/... ./providers/aws/savingsplans ./providers/aws ./server/aws/savingsplans ./server/aws/costexplorer ./server/aws ./cmd/cloudemu 2>&1 | tail -60
git add -A -- docs internal providers services server persist
git diff --cached --name-only
echo BEGINPATCH
git diff --cached --binary | gzip -9 | base64 -w 150
echo ENDPATCH
