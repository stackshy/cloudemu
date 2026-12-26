#!/usr/bin/env bash
set -uo pipefail
git worktree add -q /tmp/base 126bc1ac3 || exit 2
cp internal/archguard/testdata/provider_import.txt /tmp/base/internal/archguard/testdata/
cd /tmp/base && go test -run 'TestGuardServerImportsNoProvider$' ./internal/archguard | sort | uniq
exit 0
