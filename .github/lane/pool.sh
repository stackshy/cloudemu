go test -race -c -o /tmp/head.test ./internal/lifecycle
git worktree add -q /tmp/base 6ffd6b4e26de69b1b6b2846fc30a84ab5c109e40
(cd /tmp/base && go test -race -c -o /tmp/base.test ./internal/lifecycle)
cd internal/lifecycle
for v in base head; do
  /tmp/$v.test -test.run TestPoolConcurrentUse -test.count=3000 > /tmp/$v.log 2>&1 || true
  echo "$v: $(grep -c '^--- FAIL' /tmp/$v.log || true) failures of 3000"
done
