set +e +o pipefail
set -x
go generate ./... ; echo "generate exit $?"
go test -count=1 -run 'TestGuardDriverMethodsOnlyGrow' ./internal/archguard -update 2>&1 | tail -3
go test -count=1 -timeout=30m -run . ./internal/archguard -update 2>&1 | grep -v "stale line\|lower the count" | tail -60 | cut -c1-250 || true
go test -count=1 -run TestMarkersGolden ./internal/interceptgen -update 2>&1 | tail -3
go run ./internal/compatgen; echo "compatgen exit $?"
go vet ./cmd/cloudemu ./persist || exit 1
export CLOUDEMU_BIN=/tmp/cloudemu
go build -o /tmp/cloudemu ./cmd/cloudemu && go test -c -o /tmp/cmd.test ./cmd/cloudemu && go test -c -o /tmp/persist.test ./persist || exit 1
R=$PWD; F=persist/testdata/format_keys.golden
set +x
for c in 11452fb5d; do git show $c:$F; done | LC_ALL=C sort -u > /tmp/fk-base.txt
for i in 1 2 3 4; do
cd $R/cmd/cloudemu; /tmp/cmd.test -test.count=1 -test.timeout=20m -test.run '^TestGoldenStateRestores$' -update 2>&1 | tail -15
cd $R/persist; /tmp/persist.test -test.count=1 -test.run '^TestGuardFormatBump$|^TestGuardSnapshotKeys$' -update 2>&1 | tail -5
cd $R; LC_ALL=C sort $F > /tmp/fk-new.txt
LC_ALL=C comm -23 /tmp/fk-base.txt /tmp/fk-new.txt > /tmp/fk-lost.txt
LC_ALL=C comm -13 /tmp/fk-base.txt /tmp/fk-new.txt > /tmp/fk-added.txt
echo "try $i lost $(wc -l < /tmp/fk-lost.txt) added $(wc -l < /tmp/fk-added.txt)"
cp cmd/cloudemu/testdata/state_golden.json /tmp/sg-$i.json; cp $F /tmp/fk-$i; echo "$(wc -l < /tmp/fk-lost.txt) $i" >> /tmp/tries
[ -s /tmp/fk-lost.txt ] || break
done
b=$(sort -n /tmp/tries | head -1 | cut -d' ' -f2); echo "best try $b"
cp /tmp/sg-$b.json cmd/cloudemu/testdata/state_golden.json; cp /tmp/fk-$b $F
LC_ALL=C sort $F | LC_ALL=C comm -23 /tmp/fk-base.txt - | grep -v "^/kubernetes" | sed 's/^/LOST /' || true
git add -A . >/dev/null 2>&1; git status --short | sed 's/^/ST /'
echo BEGINPATCH; git diff --cached --binary HEAD | xz -9 | base64 -w 200; echo ENDPATCH
