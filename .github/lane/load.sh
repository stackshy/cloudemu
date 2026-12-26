CLOUDEMU_SERVE="" CLOUDEMU_SERVE_RACE=1 go test -race -v -count=1 -timeout 20m -run '^TestServeLoad$' ./cmd/cloudemu
