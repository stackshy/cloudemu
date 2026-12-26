go generate ./...
git add -A -- docs providers server services internal
echo "GENSTAT"; git diff --stat; git status --short | head -5
echo PATCHBEGIN
git diff --cached --binary HEAD -- docs '*_gen.go' | gzip -9 | base64 -w 160
echo PATCHEND
go run ./internal/compatgen
git status --short docs/compat | head
echo COMPATGEN-OK
