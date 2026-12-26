CLOUDEMU_RATCHET_BASE=8bcd1df035180c2cb4ba60950a081b58623c63e2 go test -count=1 ./internal/archguard/... 
go test -count=1 ./persist
go run ./internal/compatgen > /tmp/cg.log 2>&1; r=$?; tail -5 /tmp/cg.log; test $r = 0
go generate ./... && git status --short docs | head
golangci-lint run --timeout=9m --new-from-rev=8bcd1df035180c2cb4ba60950a081b58623c63e2 ./providers/oci/... ./server/oci/... ./server/wire/ocirest/... ./services/... ./internal/... ./providers/gcp ./providers/gcp/filestore/... ./server/gcp ./server/gcp/filestore/... ./cmd/cloudemu ./persist .
