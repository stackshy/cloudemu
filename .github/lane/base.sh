set +e
git worktree add -q /tmp/base 7149aea5a
cd /tmp/base
if go test -count=1 -run 'TestGuardNoWriteThroughGet$' ./internal/archguard > /tmp/1; then echo "green at base"; exit 1; fi
if go test -count=1 -run 'TestGuardStoredTypesHoldNoLock$' ./internal/archguard > /tmp/2; then echo "green at base"; exit 1; fi
grep -h stale /tmp/1 /tmp/2 | sed 's/^ */same at the base: /'
exit 0
