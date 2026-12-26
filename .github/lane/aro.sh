rc=0
go test -count=1 -skip 'TestErrorsGolden$' ./server/azure/aro || rc=1
git worktree add -q /tmp/base 7149aea5a
echo "== base 7149aea5a: the same test is red there"
(cd /tmp/base && go test -count=1 -run 'TestErrorsGolden$' ./server/azure/aro ./server/azure/aks)
exit $rc
