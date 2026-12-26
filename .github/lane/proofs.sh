G="$(pwd -P)"; E="$(mktemp -d)"; C=$E/clone
go test -c -o "$E/ag-new" ./internal/archguard
set +e
WRONG=$E/wrong; : > $WRONG
rm -rf "$C"; git clone -q --shared "$G" "$C"; cd -P "$C" || exit 1
git config user.name t; git config user.email t@example.com
git add . ; git commit -q -m base --allow-empty; git branch base
D=internal/archguard/testdata
guards='^(TestGuardCompatCellsOnlyGrow|TestGuardGuardsOnlyGrow|TestGuardLintConfigOnlyGrows|TestGuardRatchetsOnlyShrink|TestGuardRowFloorsOnlyRise|TestGuardCodeOwners|TestGuardRealUserLegs|TestGuardDriverMethodsOnlyGrow|TestGuardDocsNameEveryGuard|TestOwnerAllowListsDocumented)$'
run() { # run <red|green> <name>
  git add -A .; git commit -q --allow-empty -m "$2"
  out="$(cd internal/archguard && CLOUDEMU_RATCHET_BASE=base "$E/ag-new" -test.count=1 -test.run "${3:-$guards}" 2>&1)"; rc=$?
  got=green; [ $rc = 0 ] || got=red
  [ $got = "$1" ] && echo "ok    $1  $2" || { echo "WRONG want $1 got $got  $2"; echo x >> $WRONG; }
  [ $got = red ] && echo "$out" | grep -E '^ +[a-z_]+\.go:|^--- FAIL' | cut -c1-420 | head -8
  git checkout -q -f base; git clean -fdq
  git checkout -q -B work base
}
git checkout -q -B work base
run green unchanged
git mv $D/clock.txt $D/clock_sites.txt; run green "rule 12: ratchet renamed" '^TestGuardRatchetsOnlyShrink$'
git mv $D/clock.txt $D/clock_sites.txt; printf 'zz/z.go:Z\tdebt\tA1\tWS-1\n' >> $D/clock_sites.txt; run red "rule 12: ratchet renamed with an extra line" '^TestGuardRatchetsOnlyShrink$'
: > $D/clock.txt; run green "pure debt removal" '^TestGuardRatchetsOnlyShrink$'
git rm -q $D/clock.txt; run green "ratchet file deleted" '^TestGuardRatchetsOnlyShrink$'
L="$(grep -m1 '^services/dns/driver.DNS.*(' $D/driver_api.golden || grep -m1 '(' $D/driver_api.golden)"
grep -vxF "$L" $D/driver_api.golden > x; mv x $D/driver_api.golden; run red "rule 14: golden line dropped by hand" '^TestGuardRatchetsOnlyShrink$'
grep -vxF "$L" $D/driver_api.golden > x; mv x $D/driver_api.golden; printf '%s\tdecision 99\tWIP\n' "$L" >> $D/driver_api_breaks.txt; run red "rule 14: own break line" '^TestGuardRatchetsOnlyShrink$'
git rm -q internal/archguard/ipalloc_test.go; sed -i -e '/^| `TestGuardNoIPAllocInHandlers`/d' -e 's/, `TestGuardNoIPAllocInHandlers`//' docs/architecture.md; run red "rule 15: guard and its row deleted"
git mv internal/archguard/ipalloc_test.go internal/archguard/ip_alloc_test.go; sed -i 's#internal/archguard/ipalloc_test.go#internal/archguard/ip_alloc_test.go#' docs/architecture.md; run green "guard moved to another file"
sed -i -e '/^    - unused$/d' -e '/^    - gosec$/d' .golangci.yml; run red "rule 16: linters removed"
sed -i 's/min-complexity: 10/min-complexity: 8/' .golangci.yml; run green "lint limit lowered"
sed -i 's/--timeout=9m --new/--timeout=9m --issues-exit-code=0 --new/' .github/workflows/ci.yml; run red "rule 16: exit code 0"
sed -i 's#development}" \./\.\.\.#development}" ./server/...#' .github/workflows/ci.yml; run red "rule 16: ./server/... only"
python3 - <<'P'
import json
p='docs/compat/compat.json'; d=json.load(open(p)); c=next(e for e in d if 'clients' in e['providers'].get('aws',{})); del c['providers']['aws']['clients']; json.dump(d,open(p,'w'),indent=2)
P
run red "rule 24: proven cell gone"
printf 'server/serverkit.Extra.cache\tprocess\t-\tx\n' >> $D/server_state.txt; grep -v 'serverkit.flusher.dirty' $D/server_state.txt | LC_ALL=C sort > x; mv x $D/server_state.txt; run red "finding 4: unrelated state for a dropped line" '^TestGuardRatchetsOnlyShrink$'
mkdir -p server/aws; git mv internal/settle server/aws/settle; sed -i 's#^internal/settle#server/aws/settle#' $D/*.txt; for f in $D/*.txt; do LC_ALL=C sort -o $f $f; done; run red "finding 8: approval into the server layer" '^TestGuardRatchetsOnlyShrink$'
git mv internal/settle services/settle; sed -i 's#^internal/settle#services/settle#' $D/*.txt; for f in $D/*.txt; do LC_ALL=C sort -o $f $f; done; run green "package moved in its layer" '^TestGuardRatchetsOnlyShrink$'
sed -i 's/	dirty /	unsaved /;s/\.dirty\b/.unsaved/g' server/serverkit/*.go; perl -pi -e 's/\bdirty\b/unsaved/g' server/serverkit/*.go; sed -i 's/serverkit.flusher.dirty/serverkit.flusher.unsaved/' $D/server_state.txt; LC_ALL=C sort -o $D/server_state.txt $D/server_state.txt; run green "field renamed" '^TestGuardRatchetsOnlyShrink$'
sed -i '/^\/internal\/archguard/d' .github/CODEOWNERS; run red "owner line removed"
# others add a guard and shrink a ratchet on the base branch: a branch without it, then with it merged, stays green
git checkout -q base; : > $D/clock.txt; perl -0pi -e 's/\| `TestGuardClock`/| `TestGuardAaa` | r | `internal\/archguard\/aaa_test.go` | X |\n| `TestGuardClock`/' docs/architecture.md; printf 'package archguard\n\nimport "testing"\n\nfunc TestGuardAaa(t *testing.T) {}\n' > internal/archguard/aaa_test.go; git add -A .; git commit -q -m later
git checkout -q work; echo >> README.md; git commit -qam feature
one='^(TestGuardRatchetsOnlyShrink|TestGuardGuardsOnlyGrow)$'
(cd internal/archguard && CLOUDEMU_RATCHET_BASE=base "$E/ag-new" -test.run "$one" >/dev/null 2>&1) && echo "ok    green behind the base branch" || { echo "WRONG behind the base branch"; echo x >> $WRONG; }
git merge -q --no-edit base; (cd internal/archguard && CLOUDEMU_RATCHET_BASE=base "$E/ag-new" -test.run "$one" 2>&1 | tail -5; exit ${PIPESTATUS[0]}) || { echo "WRONG after merge"; echo x >> $WRONG; }
[ ! -s $WRONG ] || exit 1
