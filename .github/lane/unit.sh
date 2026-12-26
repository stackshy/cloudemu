go vet ./server/... ./providers/aws/... ./cmd/cloudemu ./internal/archguard
bash -c "go test -count=1 ./providers/aws/eks ./providers/aws/lambda ./server/wire/awsjson ./server/aws/{apigateway,apigatewayv2,bedrock,bedrockagent,bedrockagentruntime,codeartifact,ecr,efs,eks,guardduty,kafka,lambda,mq,opensearch,resourceexplorer2,sesv2}"
