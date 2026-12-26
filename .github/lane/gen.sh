git worktree add -q /tmp/b e1bead4e9
cp internal/archguard/testdata/provider_import.txt /tmp/b/internal/archguard/testdata/provider_import.txt
cd /tmp/b
go test -count=1 -run '^TestGuardServerImportsNoProvider$' ./internal/archguard || echo RED-AS-EXPECTED
cd "$GITHUB_WORKSPACE"
go generate ./...
git add -A -- docs providers server services internal
git diff --cached --stat HEAD | tail -30
echo PATCHBEGIN
git diff --cached --binary HEAD | gzip -9 | base64 -w 160
echo PATCHEND
