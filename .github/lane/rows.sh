go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -timeout 25m -v ./cmd/cloudemu -run "TestServeScope/aws/savingsplans|TestStateRoundTrip/.*/aws/(savingsplans/plan|servicequotas/request-history)"
CLOUDEMU_BIN=/tmp/cloudemu CLOUDEMU_REQUIRE_TOOLS=aws go test -count=1 -timeout 25m -v ./cmd/cloudemu -run "TestCLIRestart/(aws-savings-plan|aws-quota-request)"
