set +e
P=$(ls -d server/aws/{apigateway,apigatewayv2,bedrock,bedrockagent,bedrockagentruntime,codeartifact,ecr,efs,eks,guardduty,kafka,lambda,mq,opensearch,resourceexplorer2,sesv2} | sed 's#^#./#')
go test -count=1 ./server/wire -run TestGuardCodecCoversEveryCode -update
go test -count=1 $P ./server/wire/gcprest -run TestErrorsGolden -update 2>&1 | tail -40
echo TARBEGIN; git ls-files -mo --exclude-standard | grep golden$ | tar czf - -T - | base64; echo TAREND
go test -count=1 $P ./server/wire/... ./providers/aws/eks ./providers/aws/lambda 2>&1 | tail -150
true
