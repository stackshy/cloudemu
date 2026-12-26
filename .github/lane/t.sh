go test -count=1 ./providers/kubernetes/... ./server/serverkit ./persist ./internal/servetest
go test -count=1 ./internal/archguard/...
go test -count=1 -run 'TestGuardFormatBump|TestGuardSnapshotKeys' ./persist -update
git diff --stat
