go vet ./cmd/cloudemu ./server/kubernetes ./server/openshift/ocm
go test -count=1 -run "TestErrorsInjected|TestStatusDetails|TestErrorReason" -v ./server/aws/cloudwatch ./server/kubernetes ./server/openshift/ocm
go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v ./cmd/cloudemu -run "TestServeWireErrors/k8s/error|TestServeWireErrors/aws/error/ocm|TestCLI/CL2"
