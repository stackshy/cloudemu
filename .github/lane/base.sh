git diff --stat
go generate ./... && git diff docs | grep '^[+-]' | cut -c1-300
