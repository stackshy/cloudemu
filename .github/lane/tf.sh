set -o pipefail
go build -o /tmp/cloudemu ./cmd/cloudemu
cd contrib/terraform
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -timeout 25m -run 'TestTerraformLifecycle/aws-servicequotas|TestGuardEveryFixtureRuns' -v . 2>&1 | tail -200
