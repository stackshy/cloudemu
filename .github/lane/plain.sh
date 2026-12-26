set -e
df -h / | tail -1
go list  -deps -test -f '{{if not .ForTest}}{{.ImportPath}}{{end}}' ./... | grep -vE '\.test$|^vendor/|^github.com/stackshy/' | grep -E '^[^/]*\.[^/]*/' | sort -u > /tmp/deps.txt
wc -l < /tmp/deps.txt
xargs go build  < /tmp/deps.txt
go build  ./...
du -sh ~/.cache/go-build; df -h / | tail -1
