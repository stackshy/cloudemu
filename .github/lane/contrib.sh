set +e
rc=0; R=$PWD
for m in server realengine terraform testcontainers dockerengine; do cd $R/contrib/$m; go build ./... && go vet ./... && echo "$m ok" || { echo "$m FAIL"; rc=1; }; done
cd $R; go vet -tags kubectl ./server/kubernetes || rc=1
exit $rc
