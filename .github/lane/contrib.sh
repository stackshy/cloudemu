cd contrib/server && go test -count=1 -run 'TestSlowEngineDoesNotBlockDescribe|TestRDSEmbeddedPostgresRoundTrip|TestRestoredEngineResourcesAreReachable|TestResetKeeps' .
go run ./internal/compatgen
git diff --stat docs/compat | cat
go test -count=1 ./server/aws/rds ./server/aws/redshift ./server/aws/memorydb ./server/aws/cloudformation/... ./server/gcp/... ./server/azure/cosmospostgresql ./providers/oci/objectstorage
