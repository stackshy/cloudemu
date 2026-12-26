cd contrib/server && go test -count=1 -run "TestSlowEngineDoesNotBlockDescribe|TestRDSEmbeddedPostgresRoundTrip|TestRestoredEngineResourcesAreReachable|TestResetKeeps" . && go vet .
