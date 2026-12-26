go generate ./... || exit 1
go run ./internal/compatgen; c=$?; echo "compatgen exit $c"; [ $c = 0 ] || exit 1
git diff --stat; git diff --quiet
