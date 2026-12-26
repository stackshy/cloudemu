git add -A -N .
go generate ./...
go build ./...
go build -o /tmp/cloudemu ./cmd/cloudemu
export CLOUDEMU_BIN=/tmp/cloudemu
go test -count=1 -run '^TestGoldenStateRestores$' ./cmd/cloudemu -update
go test -count=1 -run '^TestGuardFormatBump$' ./persist -update
go test -count=1 -run '^TestGuardSnapshotKeys$' ./persist -update
go test -count=1 -run 'TestGuardDriverMethodsOnlyGrow' ./internal/archguard -update || true
git add -A -N .
echo "changed files:"; git diff --stat | tail -30
echo "@@PATCH"; git diff --binary | gzip -9 | base64 -w 150; echo "@@PATCHEND"
