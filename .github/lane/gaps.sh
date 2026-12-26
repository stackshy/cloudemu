go vet . ./services/loadbalancer/driver
go test -count=1 -v -run FromLibrary$ .
test -z "$(gofmt -l cloudemu_test.go services/loadbalancer)"
