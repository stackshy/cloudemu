MODS="server realengine"
rc=0; R=$PWD
one() { m=$1; shift; cd $R/contrib/$m; pk=$(find . -name '*_test.go' | xargs -n1 dirname | sort -u); go test -count=1 -json -timeout 40m $pk > /tmp/$m.json || { grep '"Output"' /tmp/$m.json | grep -E 'FAIL|_test.go:' | sed -E 's/.*"Output":"(.*)"}/\1/' | tail -40; rc=1; }; go -C $R run ./internal/servetest/runcheck -rows "contrib-$m/all" /tmp/$m.json || rc=1; }
for m in $MODS; do one $m; done
exit $rc
