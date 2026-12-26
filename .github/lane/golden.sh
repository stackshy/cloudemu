go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -run TestGoldenStateRestores ./cmd/cloudemu -update
go test -count=1 -run "TestGuardFormatBump|TestGuardSnapshotKeys" ./persist -update
echo GOLDEN-BEGIN; tar cz cmd/cloudemu/testdata/state_golden.json persist/testdata/format_keys.golden persist/testdata/snapshot_keys.golden | base64 -w 200; echo GOLDEN-END
