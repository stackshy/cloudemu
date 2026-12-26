go test -count=1 ./server/gcp/... ./providers/gcp/... ./server/wire/... ./server/grpc/... ./services/... ./internal/drivertest/... .
go test -count=1 ./internal/archguard/... ./persist -run TestGuard
CLOUDEMU_RATCHET_BASE=3869f81715e744a18f149394cb9e119d3f16d966 go test -count=1 ./internal/archguard/...
go test -count=1 ./providers -run TestGuard
