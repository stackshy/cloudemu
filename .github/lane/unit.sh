go run ./internal/clonegen
go run ./internal/interceptgen
go test -count=1 ./services/savingsplans/... ./services/cost/... ./providers/aws/savingsplans ./providers/aws ./server/aws/savingsplans ./server/aws/costexplorer ./server/aws/ec2 ./server/aws ./internal/coveragegen/... ./internal/interceptgen/... ./internal/clonegen/...
go test -count=1 ./internal/archguard/... ./persist -run TestGuard
