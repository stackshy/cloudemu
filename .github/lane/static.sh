go build ./...
PK=$(git diff --name-only 126bc1ac3 -- '*.go' | grep -v ^contrib | xargs -n1 dirname | sort -u | sed 's|^|./|'); echo $PK; go vet $PK && golangci-lint run --timeout=9m --new-from-rev=126bc1ac3 $PK
(cd contrib/terraform && golangci-lint run --timeout=9m --new-from-rev=126bc1ac3 ./...)
test -z "$(gofmt -l internal persist providers server services cmd contrib)"
