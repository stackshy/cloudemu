export GOEXPERIMENT=nojsonv2
git show e1bead4e9:go.mod > /tmp/old.mod; git show e1bead4e9:go.sum > /tmp/old.sum
echo "== smithy 1.28.1 must fail"
if go test -modfile=/tmp/old.mod -count=1 -run '^TestSDKCreateWithEarlyReply$' ./server/aws/elasticache > /tmp/early.log 2>&1; then echo "UNEXPECTED PASS"; exit 1; fi
grep -E "Error:|EOF|FAIL" /tmp/early.log | head
go test -race -modfile=/tmp/old.mod -c -o /tmp/old.test ./server/aws/elasticache
go test -race -c -o /tmp/new.test ./server/aws/elasticache
go version -m /tmp/old.test | grep smithy-go; go version -m /tmp/new.test | grep smithy-go
round() {
  rm -f /tmp/stop
  for i in 1 2 3 4; do (while [ ! -e /tmp/stop ]; do :; done) & done
  pids=""
  for i in 1 2 3 4 5 6 7 8 9 10; do (cd server/aws/elasticache && $1 -test.run '^TestSDKDescribeEventsLifecycleAndPaging$' -test.count=$3 > /tmp/$2-$i.log 2>&1 || true) & pids="$pids $!"; done
  for p in $pids; do wait $p; done
  touch /tmp/stop
  for f in /tmp/$2-*.log; do echo "== $f fails: $(grep -c '^--- FAIL' $f || true) last: $(tail -1 $f)"; done
}
round /tmp/old.test old 100
round /tmp/new.test new 500
for i in 1 2 3 4 5 6 7 8 9 10; do [ "$(tail -1 /tmp/new-$i.log)" = PASS ] || { grep -A6 '^--- FAIL' /tmp/new-$i.log | head -20; exit 1; }; done
echo "new: 5000 runs green"
