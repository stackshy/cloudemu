go test -count=1 ./server/azure/deployments -run WhatIf
go test -count=1 -v ./cmd/cloudemu -run TestServeInject/azure
