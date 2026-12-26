go run ./internal/coveragegen
go run ./internal/interceptgen
git add -N docs providers && git diff --no-color docs providers
