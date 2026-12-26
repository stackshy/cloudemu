expect_fail() { # name, command...
  local n="$1"; shift
  if "$@" > /tmp/out.txt 2>&1; then echo "FALSIFY $n: STILL PASSES (bad)"; BAD=1; else echo "FALSIFY $n: fails as expected: $(grep -m2 -E 'DATA RACE|_test.go:[0-9]+|saw|build failed|\.go:[0-9]+:[0-9]+:' /tmp/out.txt | tr '\n' '|')"; fi
}
BAD=0
echo "== OCM before regeneration"
expect_fail ocm go test -count=1 -run TestOCMInterceptorsAcrossRegions ./server/openshift/ocm
go run ./internal/interceptgen
git diff -- '*intercept_gen.go'
go test -count=1 ./server/openshift/ocm ./providers/openshift/ocm
mut() { # package, file, perl expression, test
  cp "$2" /tmp/keep.go
  perl -0pi -e "$3" "$2"
  if cmp -s /tmp/keep.go "$2"; then echo "FALSIFY $1: the mutation changed nothing (bad)"; BAD=1; else expect_fail "$1" go test -race -count=1 -run TestConcurrent "./$(dirname "$2")"; fi
  cp /tmp/keep.go "$2"
}
# Return the stored value itself instead of a copy.
for x in cloudids/cloudids.go:PatchEndpoint datafusion/datafusion.go:PatchInstance metastore/metastore.go:PatchService vpcaccess/vpcaccess.go:PatchConnector workflows/workflows.go:PatchWorkflow apigateway/apigateway.go:PatchGateway certificatemanager/entries.go:PatchCertificateMapEntry; do
  f="providers/gcp/${x%%:*}"; fn="${x##*:}"
  mut "$x" "$f" "s/(func \(m \*Mock\) $fn\(.*?)out := r\.Clone\(\)/\$1out := r/s"
done
mut composer providers/gcp/composer/composer.go 's/(func \(m \*Mock\) UpdateEnvironment\(.*?)out := e\.Clone\(\)/$1out := e/s'
mut datacatalog providers/gcp/datacatalog/tagtemplate.go 's/(func \(m \*Mock\) GetTagTemplate\(.*?)out := tt\.Clone\(\)/$1out := tt/s'
mut binaryauthorization providers/gcp/binaryauthorization/iam.go 's/return a\.IAMPolicy\.Clone\(\), nil/return a.IAMPolicy, nil/'
mut cloudtasks providers/gcp/cloudtasks/tasks.go 's/(func \(m \*Mock\) RunTask\(.*)return t\.Clone\(\), nil/$1return t, nil/s'
mut privateca providers/gcp/privateca/certificates.go 's/(func \(m \*Mock\) RevokeCertificate\(.*?)out := r\.Clone\(\)/$1out := r/s'
mut privateca-ca providers/gcp/privateca/authorities.go 's/(func \(m \*Mock\) transitionCA\(.*?)out := r\.Clone\(\)/$1out := r/s'
mut route53resolver providers/aws/route53resolver/outpost.go 's/(func \(m \*Mock\) GetOutpostResolver\(.*?)out := \*o\.Clone\(\)\n\n\treturn &out, nil/$1return o, nil/s'
grep -n "func copyIdentity" -A16 providers/aws/sesv2/*.go
mut sesv2 providers/aws/sesv2/identities.go 's/found, err := m\.identities\.Mutate\(name, func\(p \*\*identityData\) error \{\n\t\treturn fn\(&\(\*p\)\.id\)\n\t\}\)/d, found := m.identities.Get(name)\n\tvar err error\n\tif found {\n\t\terr = fn(\&d.id)\n\t}/'
git diff --stat
exit $BAD
