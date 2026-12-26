B=4552bab0b786be07fd7ef5c1190feb8c0fae7277
pk() { # packages with a changed go or testdata file against the base
  git diff --name-only --diff-filter=d $B -- ':!contrib' ':!docs' ':!.github' | xargs -n1 dirname | sed 's#/testdata.*##' | sort -u | while read -r d; do ls "$d"/*.go >/dev/null 2>&1 && echo "./$d"; done; }
BIG='^\./\.$|^\./cmd/cloudemu$|^\./server/serverkit$|^\./providers$|^\./persist$|^\./internal/archguard'
pk | grep -vE "$BIG" > /tmp/p; wc -l < /tmp/p
{ cat /tmp/p; if git diff --quiet $B -- server/wire; then :; else go list ./server/azure/... ./server/wire/... | sed 's#^github.com/stackshy/cloudemu/v2#.#'; fi; } | sort -u > /tmp/q; wc -l < /tmp/q
go test -count=1 -timeout=45m $(cat /tmp/q) 2>&1 | grep -v '^ok\|no test files' ; exit ${PIPESTATUS[0]}
