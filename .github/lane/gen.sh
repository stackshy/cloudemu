set +e; set +o pipefail
go test -count=1 ./server/gcp/memorystore ./server/gcp/backupdr ./server/gcp/composer ./server/gcp/alloydb ./server/gcp/artifactregistry ./server/gcp/eventarc
set -x; mkdir -p /tmp/e
go build ./... || exit 1
go generate ./... || exit 1
go test -count=1 ./internal/archguard -update 2>&1 | grep -v "^ok" | cut -c1-300
CLOUDEMU_RATCHET_BASE=f4d187d89 go test -count=1 ./internal/archguard 2>&1 | cut -c1-300
go vet . ./providers/... ./server/gcp/... ./server/wire/... ./persist ./cmd/cloudemu ./internal/... 2>&1 | grep -v "^#" | head -30
git show f4d187d89:persist/testdata/format_keys.golden > /tmp/e/fk-base.txt
E=/tmp/e; export CLOUDEMU_BIN=$E/cloudemu
R=$PWD
go build -o $E/cloudemu ./cmd/cloudemu && go test -c -o $E/cmd.test ./cmd/cloudemu && go test -c -o $E/persist.test ./persist || exit 1
ok=1
for i in 1 2; do
cd $R/cmd/cloudemu; $E/cmd.test -test.count=1 -test.timeout=20m -test.run '^TestGoldenStateRestores$' -update || exit 1
cd $R/persist; $E/persist.test -test.count=1 -test.run '^TestGuardFormatBump$|^TestGuardSnapshotKeys$' -update || exit 1
cd $R; LC_ALL=C sort persist/testdata/format_keys.golden > $E/fk-new.txt; LC_ALL=C sort $E/fk-base.txt > $E/fk-b.txt
LC_ALL=C comm -23 $E/fk-b.txt $E/fk-new.txt | grep -v '^/providers/azure/services/handlerstate/[*]/namespaces' > $E/fk-lost.txt
LC_ALL=C comm -13 $E/fk-b.txt $E/fk-new.txt | grep -v '^/providers/azure/services/iam/role' > $E/fk-added.txt
echo "try $i lost $(wc -l < $E/fk-lost.txt) added $(wc -l < $E/fk-added.txt)"
[ -s $E/fk-lost.txt ] || [ -s $E/fk-added.txt ] || { ok=0; break; }
done

cat /tmp/e/fk-lost.txt | sed "s/^/LOST /"; sed "s/^/ADDED /" /tmp/e/fk-added.txt | cut -d/ -f1-6 | sort | uniq -c
git add -N $(git ls-files -o --exclude-standard); git status --short; echo PATCHBEGIN; set +x; git diff --binary | xz -9 | base64 -w 200; echo PATCHEND
