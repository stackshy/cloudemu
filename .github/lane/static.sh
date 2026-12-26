go build ./...
go vet $(go list ./... | grep -v cmd/cloudemu$)
golangci-lint run --timeout=9m --new-from-rev=f98bacce9 . ./cmd/cloudemu ./features/intercept ./internal/archguard ./providers/aws/rds ./providers/aws/redshift ./providers/aws/sagemaker ./providers/aws/ssm ./providers/azure/mysqlflex ./providers/azure/postgresflex ./providers/azure/sql ./providers/gcp/cloudsql ./server/aws/bedrockagentruntime ./server/serverkit 
test -z "$(gofmt -l cmd features internal/archguard server/serverkit providers/aws providers/azure providers/gcp services *.go | grep -v testdata)"
