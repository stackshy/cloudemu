#!/usr/bin/env bash
set -uo pipefail
go test -run TestGuardDriverMethodsOnlyGrow ./internal/archguard -update; echo "update $?"
go generate ./... ; echo "generate $?"
go run ./internal/interceptgen; go run ./internal/clonegen; go run ./internal/coveragegen
echo "@@P1"; git diff --binary | gzip -9 | base64 -w 150; echo "@@P1E"
go run ./internal/compatgen; echo "compatgen $?"
git status --short | head -20
T="./internal/archguard/... ./persist/... ./server/azure/..."
norm() { grep -E "^(\?|ok|FAIL|---|panic)|^ +[^ ]+:[0-9]+:|^ +(line|[-+]) " "$1" | sed -E 's/\([0-9.]+s\)//; s/[0-9.]+s$//; s/\(cached\)//; s/_test.go:[0-9]+/_test.go/' | sort; }
go test $T > /tmp/new.txt 2>&1; echo "new $?"
git worktree add -q /tmp/base 126bc1ac3 && (cd /tmp/base && go test $T > /tmp/base.txt 2>&1; echo "base $?")
norm /tmp/new.txt > /tmp/n; norm /tmp/base.txt > /tmp/b
echo "base failures: $(grep -c '^FAIL.*github' /tmp/b)  mine: $(grep -c '^FAIL.*github' /tmp/n)"
echo "== diff base -> mine"; diff /tmp/b /tmp/n | cut -c1-300 | head -150
exit 0
