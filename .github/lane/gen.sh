git add -A . ; git -c user.name=x -c user.email=x@x commit -qm base --allow-empty
rc=0
go run ./internal/interceptgen || rc=1
go run ./internal/coveragegen || rc=1
go run ./internal/clonegen || rc=1
go vet ./services/secrets/... ./providers/oci/... ./server/oci/... || rc=1
go test -count=1 ./internal/archguard -run 'TestGuardDriverMethodsOnlyGrow' -update || rc=1
go test -count=1 ./internal/archguard ./internal/interceptgen ./internal/coveragegen ./internal/clonegen ./providers/oci ./providers/oci/vault ./server/oci/vault ./server/oci || rc=1
echo "PATCH-BEGIN"; git add -A .; git diff --cached --binary | gzip -9 | base64 -w 200; echo "PATCH-END"
exit $rc
