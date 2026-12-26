go vet ./server/... ./providers/... ./cmd/cloudemu ./internal/archguard && echo VETOK
go test -count=1 ./server/wire -run TestGuardCodecCoversEveryCode -update
go test -count=1 -p 3 $(git ls-files 'server/**/testdata/errors.golden' | sed 's#/testdata/errors.golden##;s#^#./#') -run TestErrorsGolden -update 2>&1 | grep -v '^ok'
git diff --stat -- '*.golden' | tail -60
echo TARBEGIN; git ls-files -mo --exclude-standard | grep golden$ | tar czf - -T - | base64; echo TAREND
