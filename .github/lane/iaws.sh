export CLOUDEMU_LEG=aws
docker build -q -t cloudemu:ci . && docker build -q -f contrib/server/Dockerfile -t cloudemu-engines:ci . && go build -o /tmp/cloudemu ./cmd/cloudemu
export CLOUDEMU_IMAGE=cloudemu:ci CLOUDEMU_ENGINES_IMAGE=cloudemu-engines:ci CLOUDEMU_REQUIRE_TOOLS=docker
mkdir -p /tmp/a/realuser-aws-json /tmp/a/realuser-nightly-aws-json
go test -count=1 -json -timeout 30m ./cmd/cloudemu ./internal/servetest > /tmp/a/realuser-aws-json/image.json || { grep '"Output"' /tmp/a/realuser-aws-json/image.json | grep -E 'FAIL|_test.go:' | sed -E 's/.*"Output":"(.*)"}/\1/' | grep -v 'SDK\|servetest-skip' | head -60; echo ROWSFAILED; }
go run ./internal/servetest/runcheck -update /tmp/a
git add -A internal/servetest
echo BEGINPATCH; git diff --cached --binary HEAD -- internal/servetest | xz -9 | base64 -w 200; echo ENDPATCH
