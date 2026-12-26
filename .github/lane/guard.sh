CLOUDEMU_RATCHET_BASE=e1bead4e954e1c9e2e2e16312c7711a0d000ad46 go test -count=1 ./internal/archguard/... ./internal/interceptgen
go test -count=1 ./persist -run TestGuard
CLOUDEMU_SERVE=guards go test -count=1 ./providers -run TestGuard
CLOUDEMU_SERVE=guards go test -count=1 ./cmd/cloudemu ./server/serverkit ./internal/servetest/...
