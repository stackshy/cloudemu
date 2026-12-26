set -e
go build -o /tmp/cloudemu ./cmd/cloudemu
export CLOUDEMU_BIN=/tmp/cloudemu
go test -count=1 -run '^TestGoldenStateRestores$' ./cmd/cloudemu -update
go test -count=1 -run 'TestGuardFormatBump' ./persist -update
go test -count=1 -run 'TestGuardSnapshotKeys' ./persist -update
wc -c cmd/cloudemu/testdata/state_golden.json; wc -l persist/testdata/format_keys.golden
go test -count=1 ./persist
echo B64BEGIN
tar czf - cmd/cloudemu/testdata/state_golden.json persist/testdata/format_keys.golden persist/testdata/snapshot_keys.golden | base64 -w 4000
echo B64END
