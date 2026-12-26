go test -count=1 ./services/iam/... ./providers/gcp/oauth ./providers/gcp/cloudbilling ./providers/gcp/iam ./providers/gcp ./server/gcp/oauth ./server/gcp/iam ./server/gcp ./server/gcp/cloudbilling ./server/serverkit ./internal/servetest ./internal/coveragegen ./internal/interceptgen ./internal/clonegen
go test -count=1 ./internal/archguard/...
go test -count=1 ./persist
go test -race -count=1 ./providers/gcp/oauth ./providers/gcp/cloudbilling ./server/gcp/oauth
