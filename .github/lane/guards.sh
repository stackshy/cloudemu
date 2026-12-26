CLOUDEMU_RATCHET_BASE=e1bead4e9 go test -count=1 ./internal/archguard/... ./persist -run TestGuard
go test -count=1 -run TestGuard ./providers ./server/serverkit ./internal/interceptgen ./cmd/cloudemu
go test -race -count=1 ./providers/gcp ./providers/gcp/gke ./providers/gcp/managedkafka ./providers/gcp/alloydb ./providers/gcp/cloudrun ./providers/gcp/securesourcemanager ./providers/gcp/spanner ./server/gcp ./server/gcp/sharedpath
