set -euo pipefail
go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -run TestGoldenStateRestores ./cmd/cloudemu -update
go test -count=1 -run TestGuardFormatBump ./persist -update
go test -count=1 -run TestGuardSnapshotKeys ./persist -update
git status --short
echo GOLDEN-BEGIN
tar cz cmd/cloudemu/testdata/state_golden.json persist/testdata | base64 -w 4000
echo GOLDEN-END
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -run TestGoldenStateRestores ./cmd/cloudemu
go test -count=1 ./persist
