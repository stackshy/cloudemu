export CLOUDEMU_LEG=azure
go build -o /tmp/cloudemu ./cmd/cloudemu
export CLOUDEMU_BIN=/tmp/cloudemu
mkdir -p /tmp/a/realuser-azure-json /tmp/a/realuser-nightly-azure-json
go test -count=1 -json -timeout 30m ./cmd/cloudemu ./internal/servetest > /tmp/a/realuser-azure-json/binary.json || { grep '"Output"' /tmp/a/realuser-azure-json/binary.json | grep -E 'FAIL|_test.go:' | sed -E 's/.*"Output":"(.*)"}/\1/' | grep -v 'SDK' | head -60; echo ROWSFAILED; }
if [ azure = gcp ]; then CLOUDEMU_SERVE_RACE=1 go test -count=1 -json -timeout 30m -run '^TestServeLoad$' ./cmd/cloudemu > /tmp/a/realuser-nightly-azure-json/nightly-race.json || echo RACEFAILED; fi
go run ./internal/servetest/runcheck -update /tmp/a
git add -A internal/servetest
echo BEGINPATCH; git diff --cached --binary HEAD -- internal/servetest | xz -9 | base64 -w 200; echo ENDPATCH
