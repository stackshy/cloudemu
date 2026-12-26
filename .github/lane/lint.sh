set +e +o pipefail
export GOLANGCI_LINT_CACHE=/tmp/gl
golangci-lint run --timeout=40m --new-from-rev=origin/development ./...; c=$?
CLOUDEMU_RATCHET_BASE=origin/development go test -count=1 -run Ratchet ./internal/archguard 2>&1 | cut -c1-330 | grep "ratchet_test"
exit $c
