set -x
go run ./internal/clonegen
gofmt -l providers/oci providers/openshift services/monitoring services/compute || true
git add -N -- '*clone_gen.go'
git diff --name-only -- '*clone_gen.go' | tar czf /tmp/g.tgz -T -
set +x
echo BEGINGEN; base64 -w 200 /tmp/g.tgz; echo ENDGEN
set -x
go build ./providers/... || true
go vet ./providers/oci/... ./providers/openshift/... ./server/oci/... ./services/compute/... ./services/monitoring/... || true
go test -count=1 ./providers/oci/... ./providers/openshift/... ./server/oci/... ./server/openshift/... 2>&1 | grep -v '^ok' | tail -150
