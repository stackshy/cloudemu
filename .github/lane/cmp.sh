set +e +o pipefail
git worktree add -q /tmp/b e1bead4e9
one() {
  go test -count=1 -run '^TestErrorsGolden$' ./server/azure/... 2>&1 | grep -vE '^(ok|\?)' 
  go test -count=1 -run '^TestGuardFormatBump$' ./persist 2>&1
  go test -count=1 -run '^TestGoldenStateRestores$' ./cmd/cloudemu 2>&1 | grep 'golden_state_test'
}
norm() { sed -E 's/\(?[0-9.]+s\)?//g; s/[a-z_]+_test\.go:[0-9]+/T/' ; }
one | norm > /tmp/new.txt
cd /tmp/b && one | norm > /tmp/old.txt
wc -l /tmp/new.txt /tmp/old.txt
echo CMPBEGIN; diff /tmp/old.txt /tmp/new.txt && echo SAME-REDS
