#!/usr/bin/env bash
# rewrites the error goldens and prints the changed ones as a base64 tar
D=$(grep -rl --include=errors_test.go TestErrorsGolden server | xargs -n1 dirname | sort -u | sed 's|^|./|')
go test -count=1 -run '^TestErrorsGolden$' $D -update 2>&1 | grep -v '^ok' || true
go test -count=1 -run '^TestGuardCodecCoversEveryCode$' ./server/wire -update
echo GOLD-BEGIN
tar czf - $(git status --short -- '*.golden' | awk '{print $2}') | base64 -w 160
echo GOLD-END
