go run ./internal/clonegen
go generate ./...
go test -count=1 -run 'TestGuardFormatBump' ./persist -update
go test -count=1 -run 'TestGuardSnapshotKeys' ./persist -update
git add -A -N . ':!.github/lane' ':!.github/workflows/lane.yml'
echo "@@DIFF"; git diff -- . ':!.github'; echo "@@ENDDIFF"
git diff --exit-code --stat -- . ':!.github'
