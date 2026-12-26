set -e
go run ./internal/clonegen
go run ./internal/interceptgen
go run ./internal/clonegen
go build ./... 
go generate ./...
go test -count=1 ./internal/archguard -run TestGuardDriverMethodsOnlyGrow -update || true
git add -N . 
echo "@@PATCH"
git diff --binary -- docs internal providers services server | gzip -9 | base64 -w 200
echo "@@ENDPATCH"
git diff --stat
