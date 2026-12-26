#!/usr/bin/env bash
# Tests of the changed area on this commit and on its base; only differences count.
set +e; set -uo pipefail
T="./internal/archguard/... ./persist/... ./providers/azure/... ./server/azure/... ./services/logging/... ./services/iam/... ./services/serverless/..."
go test $T > /tmp/new.txt 2>&1; echo "new $?"
grep -E '^(FAIL|--- FAIL|panic)' /tmp/new.txt | sort
P=$(grep -E '^FAIL.*github' /tmp/new.txt | awk '{print $2}' | sed 's#github.com/stackshy/cloudemu/v2#.#')
[ -z "$P" ] && exit 0
git worktree add -q /tmp/base 126bc1ac3 || exit 2
f() { grep -vE '^(ok|FAIL.*github)' "$1" | sed -E 's/\([0-9.]+s\)//; s/_test.go:[0-9]+/_test.go/'; }
go test $P > /tmp/n.txt 2>&1
(cd /tmp/base && go test $P > /tmp/b.txt 2>&1)
echo "== failing on base"; grep -E '^FAIL.*github' /tmp/b.txt
echo "== diff base -> new"; diff <(f /tmp/b.txt) <(f /tmp/n.txt) && { echo same; exit 0; }; exit 1
