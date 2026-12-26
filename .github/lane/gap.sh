set -e
git worktree add -f /tmp/w 91a727179
cd /tmp/w && go build -o /tmp/old ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/old go test -count=1 -v -run 'TestServeStateRoundTrip/.*/gcp/operation/(sql|name-not-reused-sql|resourcemanager)' ./cmd/cloudemu 2>&1 | grep -E "^ *--- |gap|FAIL|ok" | cut -c1-220 | tail -60
