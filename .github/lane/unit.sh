set -uo pipefail
BASE=e1bead4e954e1c9e2e2e16312c7711a0d000ad46
P="./providers/azure/... ./server/azure/... ./server/wire/azurearm/... ./server/serverkit/... ./compat/azure/... ./cmd/cloudemu ./internal/archguard/... ./internal/interceptgen/... ./internal/clonegen/... ./internal/coveragegen/... ./persist ./providers ./features/... ."
names() { go test -count=1 $P 2>&1 | tee "$1" | grep -E '^ *--- FAIL|^FAIL.*(build|setup) failed|^panic' | sed -E 's/ \([0-9.]+s\)//' | sort > "$1.names"; grep -E '^FAIL\s+github' "$1" | awk '{print $2}' | sort > "$1.pkgs"; }
git worktree add -q /tmp/base $BASE || exit 1
names /tmp/head.txt
(cd /tmp/base && names /tmp/base.txt)
echo "== failing packages, base"; cat /tmp/base.txt.pkgs
echo "== failing packages, head"; cat /tmp/head.txt.pkgs
echo "== tests: < base only, > head only"; diff /tmp/base.txt.names /tmp/head.txt.names
new=$(comm -13 /tmp/base.txt.names /tmp/head.txt.names; comm -13 /tmp/base.txt.pkgs /tmp/head.txt.pkgs)
[ -z "$new" ] && { echo "NO NEW FAILURE"; exit 0; }
echo "NEW FAILURES: $new"; for t in $(echo "$new" | grep -o 'Test[A-Za-z0-9_]*' | sort -u); do grep -A15 -- "--- FAIL: $t" /tmp/head.txt | cut -c1-300; done; exit 1
