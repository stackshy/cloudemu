go run ./internal/compatgen
git diff --exit-code docs/compat
go test -race -count=1 ./server/wire/... ./server/aws/dynamodb ./server/aws/sqs ./server/azure/keyvault ./server/azure/blobstorage ./providers/azure/keyvault
git worktree add -q /tmp/base 69b53b778d129a51a9d7d39df8c0f612a498271b && cd /tmp/base && go test -count=1 ./persist -run TestGuard
