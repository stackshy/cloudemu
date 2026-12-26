docker build -q -t cloudemu:local .
CLOUDEMU_IMAGE=cloudemu:local go test -count=1 -run TestGuardInjectReachesEveryListener ./cmd/cloudemu
CLOUDEMU_IMAGE=cloudemu:local go test -count=1 -run ^TestCLI$/^CL2$ ./cmd/cloudemu
