BASE=$(git rev-parse HEAD); set +eo pipefail; miss=0
go test -c -o /tmp/archguard.test ./internal/archguard
run() { # name, -run pattern, wanted text
  out="$(cd internal/archguard && CLOUDEMU_RATCHET_BASE=$(git rev-parse HEAD) /tmp/archguard.test -test.run "$2" 2>&1)"; rc=$?
  if [ $rc != 0 ] && grep -qF -- "$3" <<< "$out"; then echo "RED as wanted: $1"; grep -F -- "$3" <<< "$out" | head -1 | cut -c1-420; else miss=1; echo "NOT CAUGHT: $1 (rc $rc)"; tail -5 <<< "$out"; fi
  git checkout -q -- . ; git clean -fdq
}
ALL='^(TestGuardNoBareSkips|TestGuardRowFloorsOnlyRise|TestGuardRowListsMatchTests|TestGuardEveryModuleChecked)$'
out="$(cd internal/archguard && CLOUDEMU_RATCHET_BASE=$(git rev-parse HEAD) /tmp/archguard.test -test.run "$ALL" 2>&1)" && echo "GREEN on the tree" || { echo "tree is red"; tail -20 <<< "$out"; exit 1; }
f=providers/aws/s3/copy_test.go
perl -0pi -e 's/(func Test\w+\(t \*testing\.T\) \{\n)/$1\tt.Skip("flaky")\n/' $f;                    run "t.Skip in $f" "$ALL" "$f"
f=$(ls providers/aws/s3/*listing*_test.go | head -1); printf '//go:build ignore\n\n' | cat - $f > /tmp/ig && cp /tmp/ig $f; run "go:build ignore on $f" "$ALL" "no CI job builds this test file"
f=$(ls providers/gcp/servicedirectory/*_test.go | head -1); rm $f;                                       run "deleted $f" "$ALL" "is gone"
perl -0pi -e 's/(func TestRunResetSeed\(t \*testing\.T\) \{\n)/$1\tt.Skip("x")\n/' contrib/testcontainers/cloudemu_test.go; run "t.Skip in contrib/testcontainers" "$ALL" "contrib/testcontainers/cloudemu_test.go"
perl -pi -e 's/go test -count=1 -json (\.\/\.\.\. \| tee "\$RUNNER_TEMP\/testcontainers)/go test -count=1 -json -run TestWithEnforceAuthAppendsCmd $1/' .github/workflows/ci.yml; run "-run on the testcontainers step" "$ALL" "contrib-testcontainers/all"
sed -i '5s/.*/cmd\/cloudemu:TestANewRow/' internal/servetest/runcheck/rows/realuser-image/azure.txt;   run "a new row in place of a lost one" "$ALL" "lost the row"
sed -i 's/^realuser-image\/azure .*/realuser-image\/azure 200/' internal/servetest/runcheck/rows.txt; run "lowered floor" "$ALL" "went down from"

perl -pi -e 's/go test -count=1 -json (\.\/\.\.\. \| tee "\$RUNNER_TEMP\/server)/go test -count=1 -json -skip TestX $1/' .github/workflows/ci.yml; run "-skip on the contrib/server step" "$ALL" "contrib-server/all"
f=$(grep -l '^func TestServeLoad(' cmd/cloudemu/*_test.go); sed -i 's/^func TestServeLoad(/func TestServeLoadOld(/' $f; run "a renamed test still in a row list" "$ALL" "the package has no such test"
exit $miss
