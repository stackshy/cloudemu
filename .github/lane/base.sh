git worktree add /tmp/base e1bead4e9
cd /tmp/base
go test -count=1 ./persist ./server/wire ./server/wire/azurearm ./internal/servetest/runcheck 2>&1 | grep -E '^(ok|FAIL|---)|gone or retyped' | cut -c1-200 | head -40
