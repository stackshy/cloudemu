go test -count=1 ./internal/servetest ./server/kubernetes ./server/azure ./server/gcp ./server/oci ./server/aws ./server ./server/grpc/... ./contrib/... 
go test -count=1 ./server/serverkit
go test -count=1 ./internal/archguard/... ./internal/servetest/... ./persist -run TestGuard
CLOUDEMU_RATCHET_BASE=e1bead4e9 go test -count=1 -run "^(TestGuardRatchetsOnlyShrink|TestGuardRowFloorsOnlyRise)$" ./internal/archguard
