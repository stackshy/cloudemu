set +e +o pipefail
B=c325a95d9fa0d1bdbdf7d6f67a34b2b9ab2e6c16
pk() { # packages with a changed go or testdata file against the base
  git diff --name-only --diff-filter=d $B -- ':!contrib' ':!docs' ':!.github' | xargs -n1 dirname | sed 's#/testdata.*##' | sort -u | while read -r d; do ls "$d"/*.go >/dev/null 2>&1 && echo "./$d"; done; }
BIG='^\./\.$|^\./cmd/cloudemu$|^\./server/serverkit$|^\./providers$|^\./persist$|^\./internal/archguard'
CLOUDEMU_RATCHET_BASE=origin/arch/pr2 go test -count=1 -timeout=40m ./internal/archguard/... || rc=1
echo RATCHET-DEV; CLOUDEMU_RATCHET_BASE=origin/development go test -count=1 -run Ratchet ./internal/archguard 2>&1 | cut -c1-330 | grep "ratchet_test"; echo RATCHET-END
go test -count=1 -timeout=40m . ./server/serverkit ./providers ./persist || rc=1
go build -o /tmp/cloudemu ./cmd/cloudemu && CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -timeout=50m ./cmd/cloudemu 2>&1 | grep -v SDK | cut -c1-400 | tail -150; [ ${PIPESTATUS[0]} = 0 ] || rc=1
go generate ./... && go run ./internal/compatgen; echo "gen exit $?"
git status --short | grep -v lane; git diff --exit-code --stat -- . ':!.github' || rc=1
exit ${rc:-0}
