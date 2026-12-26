CLOUDEMU_RATCHET_BASE=$(git rev-parse d387d6568) go test -count=1 -timeout=40m ./internal/archguard/... ./internal/servetest/... ./internal/coveragegen
go test -count=1 -timeout=40m -run TestGuard ./persist ./providers ./cmd/cloudemu
