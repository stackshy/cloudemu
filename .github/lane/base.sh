set +e
go test -count=1 ./persist -run TestGuard 2>&1 | grep -- "---\|^ok\|^FAIL"
go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 ./cmd/cloudemu -run TestGoldenStateRestores 2>&1 | cut -c1-300 | head -12
true
