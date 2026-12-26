set -e
go run ./internal/clonegen; go run ./internal/interceptgen
go build -o /tmp/cloudemu ./cmd/cloudemu
cd contrib/terraform
CLOUDEMU_TF_LEG=gcp CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v -run 'TestTerraformLifecycle/gcp-cloudbilling|TestGuardEveryFixtureRuns' .
