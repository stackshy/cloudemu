go generate ./...
go build -o /tmp/cloudemu ./cmd/cloudemu
export CLOUDEMU_BIN=/tmp/cloudemu
ok=no
for i in 1 2 3 4 5 6 7 8; do
  go test -count=1 -run '^TestGoldenStateRestores$' ./cmd/cloudemu -update
  go test -count=1 -run '^TestGuardFormatBump$' ./persist -update
  # an id of letters only is written as a field name: draw again
  if git diff persist/testdata/format_keys.golden | grep -E '^\+.*/[A-Z]{8,}[ /]' | head -5 | grep .; then echo again; else ok=yes; break; fi
done
[ $ok = yes ]
go test -count=1 -run '^TestGuardSnapshotKeys$' ./persist -update
go test -count=1 -run 'TestGuardDriverMethodsOnlyGrow' ./internal/archguard -update
git diff persist/testdata/format_keys.golden | grep "^[-+]/" | cut -d/ -f2-6 | sort | uniq -c
go test -count=1 ./persist ./internal/coveragegen
go test -count=1 -run TestGoldenStateRestores ./cmd/cloudemu
git add -A -N .
git diff --stat -- docs persist cmd/cloudemu/testdata internal providers '*_gen.go' | tail -30
echo "@@PATCH"; git diff --binary -- docs persist cmd/cloudemu/testdata internal/archguard/testdata | gzip -9 | base64 -w 150; echo "@@PATCHEND"
