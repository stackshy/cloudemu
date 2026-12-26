go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v ./cmd/cloudemu -run 'TestServeWireErrors/azure/error/(keyvault-throttled|blob-throttled)|TestCLI$/CL4/keyvault-secret-missing'
go test -count=1 -v ./server/azure/keyvault ./server/azure/blobstorage -run TestErrorsInjected
