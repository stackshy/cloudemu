export CLOUDEMU_LEG=other
go build -o /tmp/cloudemu ./cmd/cloudemu
export CLOUDEMU_BIN=/tmp/cloudemu
mkdir -p /tmp/a/realuser-other-json /tmp/a/realuser-nightly-other-json
go test -count=1 -json -timeout 30m ./cmd/cloudemu ./internal/servetest > /tmp/a/realuser-other-json/binary.json || { grep '"Output"' /tmp/a/realuser-other-json/binary.json | grep -E 'FAIL|_test.go:' | sed -E 's/.*"Output":"(.*)"}/\1/' | grep -v 'SDK' | head -60; echo ROWSFAILED; }
if [ other = gcp ]; then CLOUDEMU_SERVE_RACE=1 go test -count=1 -json -timeout 30m -run '^TestServeLoad$' ./cmd/cloudemu > /tmp/a/realuser-nightly-other-json/nightly-race.json || echo RACEFAILED; fi
go run ./internal/servetest/runcheck -update /tmp/a
git add -A internal/servetest
echo BEGINPATCH; git diff --cached --binary HEAD -- internal/servetest | xz -9 | base64 -w 200; echo ENDPATCH
