go run ./internal/clonegen
git status --short | head -5
go vet ./providers/oci/... ./providers/openshift/... ./providers/kubernetes
go test -race -count=1 ./providers/oci/... ./providers/openshift/...
go test -race -count=1 -run TestConcurrent ./providers/kubernetes
