go test -c -o /tmp/lc.new ./internal/lifecycle
/tmp/lc.new -test.run "TestPoolConcurrentUse$" -test.count=5000 2>&1 | grep -c "^--- FAIL" ; true
git show 0598a6321:internal/lifecycle/pool.go > internal/lifecycle/pool.go && rm internal/lifecycle/boundary*.go && go test -c -o /tmp/lc.old ./internal/lifecycle
/tmp/lc.old -test.run "TestPoolConcurrentUse$" -test.count=5000 2>&1 | grep -c "^--- FAIL" ; true
