set +e +o pipefail
B=c325a95d9fa0d1bdbdf7d6f67a34b2b9ab2e6c16
pk() { # packages with a changed go or testdata file against the base
  git diff --name-only --diff-filter=d $B -- ':!contrib' ':!docs' ':!.github' | xargs -n1 dirname | sed 's#/testdata.*##' | sort -u | while read -r d; do ls "$d"/*.go >/dev/null 2>&1 && echo "./$d"; done; }
BIG='^\./\.$|^\./cmd/cloudemu$|^\./server/serverkit$|^\./providers$|^\./persist$|^\./internal/archguard'
pk | grep -vE "$BIG" > /tmp/p; wc -l < /tmp/p
{ cat /tmp/p; if git diff --quiet $B -- server/wire; then :; else go list ./server/azure/... ./server/wire/... | sed 's#^github.com/stackshy/cloudemu/v2#.#'; fi; } | sort -u > /tmp/q; wc -l < /tmp/q
go test -count=1 -timeout=45m $(cat /tmp/q) > /tmp/u.log 2>&1; c=$?; grep -c '^ok' /tmp/u.log; grep -v '^ok\|no test files' /tmp/u.log | cut -c1-400 | head -400; exit $c
