#!/usr/bin/env bash
set +e; set -uo pipefail
git add -A . ; git -c user.name=x -c user.email=x@x commit -qm s || true
go generate ./... >/dev/null; echo "generate $?"
go run ./internal/compatgen >/tmp/c.txt 2>&1; rc=$?; tail -3 /tmp/c.txt; echo "compatgen $rc"
git status --short | head; [ $rc = 0 ] && git diff --quiet
