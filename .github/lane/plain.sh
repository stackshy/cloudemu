set -e
df -h / | tail -1
go list  -deps -test -f '{{if not .ForTest}}{{.ImportPath}}{{end}}' ./... | grep -vE '\.test$|^vendor/|^github.com/stackshy/' | grep -E '^[^/]*\.[^/]*/' | sort -u > /tmp/deps.txt
wc -l < /tmp/deps.txt
xargs go build  < /tmp/deps.txt
go build  ./...
go vet ./... || echo "vet reported problems; its saved results still help"
du -sh ~/.cache/go-build; df -h / | tail -1
