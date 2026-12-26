git worktree add -q /tmp/base e1bead4e9
cp server/gcp/management_chaos_sdk_test.go /tmp/base/server/gcp/
cp providers/gcp/management_drivers_test.go /tmp/base/providers/gcp/
cd /tmp/base
go test -count=1 -run 'ReachesManagementServices' ./server/gcp 2>&1 | tail -60 || true
go test -count=1 -run 'TestManagementDrivers' ./providers/gcp 2>&1 | tail -20 || true
