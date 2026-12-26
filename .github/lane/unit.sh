go test -count=1 ./providers/gcp/... ./server/gcp/... ./providers/oci/... ./server/oci/... ./server/wire/gcprest
go test -count=1 ./providers/operations ./providers/kubernetes ./server/kubernetes ./server/serverkit ./persist ./services/scope ./internal/idgen ./internal/ociwork .
go test -count=1 ./internal/archguard/... ./persist -run TestGuard
