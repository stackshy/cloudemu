set +e; set +o pipefail
go run ./internal/clonegen; go run ./internal/interceptgen
go vet ./... 2>&1 | grep -v "^#" | head -40
go test -count=1 ./providers/oci/... ./server/oci/... ./server/openshift/... ./providers/openshift/... ./providers/kubernetes ./server/kubernetes/... ./server/serverkit/... ./internal/... ./persist ./config ./providers/azure/tablestorage ./server/azure/tablestorage ./providers/aws/eks ./server/gcp/gke ./server/azure/aks 2>&1 | grep -vE "^ok|no test files" | cut -c1-300 | head -120
git add -N $(git ls-files -o --exclude-standard); git status --short; echo PATCHBEGIN; git diff --binary | xz -9 | base64 -w 200; echo PATCHEND
