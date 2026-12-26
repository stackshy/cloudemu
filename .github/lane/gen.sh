#!/usr/bin/env bash
rc=0
go generate ./... || rc=1
git status --porcelain | head; [ -z "$(git status --porcelain)" ] || rc=1
go run ./internal/compatgen; c=$?; echo "compatgen exit $c"; [ $c = 0 ] || rc=1
git diff --stat | tail -3; git diff --quiet || rc=1
exit $rc
