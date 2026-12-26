go test -count=1 -v -run "NotImplemented" ./server/gcp ./server/oci ./server/azure
go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v -run "TestServeRouter/(gcp|oci)/router/unknown" ./cmd/cloudemu
