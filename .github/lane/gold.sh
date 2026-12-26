P=$(ls -d server/aws/{apigateway,apigatewayv2,bedrock,bedrockagent,bedrockagentruntime,codeartifact,ecr,efs,eks,guardduty,kafka,lambda,mq,opensearch,resourceexplorer2,sesv2} | sed 's#^#./#')
go test -count=1 ./server/wire -run TestGuardCodecCoversEveryCode -update
go test -count=1 $P -run TestErrorsGolden -update
echo TARBEGIN; git ls-files -mo --exclude-standard -- '*.golden' '*/testdata/*' | tar czf - -T - | base64; echo TAREND
