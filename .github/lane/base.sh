git checkout -q f572896b7
go test -count=1 ./persist
git checkout -q 8debba68c
go test -count=1 ./persist ./internal/archguard
