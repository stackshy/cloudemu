go test -count=1 ./internal/archguard/... ./persist -run TestGuard|Fixtures|Ratchet
go test -count=1 ./errors ./internal/archguard
CLOUDEMU_RATCHET_BASE=f572896b7 go test -count=1 ./internal/archguard -run TestGuardRatchetsOnlyShrink
