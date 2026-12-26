set +e
rc=0
go build ./... || rc=1
go vet ./... || rc=1
(cd contrib/server && go vet ./...) || rc=1
F=$(git diff --name-only --diff-filter=d e1bead4e9 -- '*.go')
test -z "$(gofmt -l $F | tee /dev/stderr)" || rc=1
CLOUDEMU_RATCHET_BASE=e1bead4e9 go test -count=1 ./internal/archguard/... || rc=1
go test -count=1 -run TestGuard ./persist ./providers ./providers/aws || rc=1
golangci-lint run --timeout=20m --new-from-rev=e1bead4e9 $(for f in $F; do dirname ./$f; done | sort -u) || rc=1
exit $rc
