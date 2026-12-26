git checkout -q f572896b7
go test -count=1 ./persist -run TestGuardFormatBump
go run ./internal/compatgen
git diff --stat --exit-code docs/compat
