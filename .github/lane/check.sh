go build ./...
CLOUDEMU_RATCHET_BASE=6ffd6b4e26de69b1b6b2846fc30a84ab5c109e40 go test -count=1 ./internal/archguard/...
go test -count=1 ./persist -run TestGuard
golangci-lint run --timeout=9m --new-from-rev=6ffd6b4e26de69b1b6b2846fc30a84ab5c109e40 ./config ./internal/enginetest ./internal/interceptgen ./internal/lifecycle ./seed ./server/gcp/eventarc ./server/serverkit ./services/cache/cacheengine ./services/eventbus/driver ./services/relationaldb/dbengine ./providers/aws/rds ./providers/aws/redshift ./providers/aws/memorydb ./providers/aws/cloudformation ./providers/gcp/memorystore ./providers/gcp/cloudsql ./providers/gcp/alloydb ./providers/azure/postgresflex ./providers/azure/mysqlflex ./providers/azure/cosmospostgresql ./providers/gcp/eventarc
go vet ./config ./internal/enginetest ./internal/interceptgen ./internal/lifecycle ./seed ./server/gcp/eventarc ./server/serverkit ./services/cache/cacheengine ./services/eventbus/driver ./services/relationaldb/dbengine ./providers/aws/rds ./providers/aws/redshift ./providers/aws/memorydb ./providers/aws/cloudformation ./providers/gcp/memorystore ./providers/gcp/cloudsql ./providers/gcp/alloydb ./providers/azure/postgresflex ./providers/azure/mysqlflex ./providers/azure/cosmospostgresql ./providers/gcp/eventarc
go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -run "TestServeStateRoundTrip//(aws|gcp|azure)" ./cmd/cloudemu
go generate ./...; git diff --stat | cat
