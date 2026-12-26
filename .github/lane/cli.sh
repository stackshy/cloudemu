go build -o /tmp/cloudemu ./cmd/cloudemu
which gcloud aws az
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v -timeout=40m -run "^(TestCLI|TestCLIRestart)$" ./cmd/cloudemu
