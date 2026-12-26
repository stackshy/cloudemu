set -e
go generate ./... >/tmp/gen.log 2>&1 || { tail -20 /tmp/gen.log; exit 1; }
go build ./...
git status --short
echo PATCH-BEGIN
git diff | base64 -w0; echo
echo PATCH-END
