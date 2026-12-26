go test -count=1 ./server/aws/apigateway ./server/azure/blobstorage -run TestAccessDeniedGatewayResponse\|TestAuthErrorIsStorageXML -v
