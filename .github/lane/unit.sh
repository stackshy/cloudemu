go test -count=1 ./internal/servetest/runcheck
go test -count=1 ./internal/servetest/runcheck -skip TestTerraformFloorsCountLifecycleSteps
go test -count=1 ./internal/archguard/... ./providers/gcp/cloudasset ./server/gcp/cloudasset
