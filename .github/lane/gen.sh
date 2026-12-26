go generate ./... && git diff --exit-code --stat -- . ':!docs/coverage/README.md' ':!docs/coverage/aws' ':!docs/coverage/coverage.json' && git diff -- docs/coverage | grep '^[-+]' ; test -z "$(git diff -- docs/coverage | grep '^[-+]' | grep -v '^[-+][-+]' | grep -v -i 'cloudformation\|TickPhase\|Operations (2\|[{}]')"
go run ./internal/compatgen
