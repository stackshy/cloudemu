BAD=0
mut() {
  cp "$2" /tmp/keep.go
  perl -0pi -e "$3" "$2"
  if cmp -s /tmp/keep.go "$2"; then echo "FALSIFY $1: the mutation changed nothing (bad)"; BAD=1
  elif go test -race -count=1 -run TestConcurrent "./$(dirname "$2")" > /tmp/out.txt 2>&1; then echo "FALSIFY $1: STILL PASSES (bad)"; BAD=1
  elif grep -qE 'DATA RACE|concurrent map|--- FAIL' /tmp/out.txt; then echo "FALSIFY $1: fails as expected: $(grep -m1 -E 'DATA RACE|concurrent map|--- FAIL' /tmp/out.txt)"
  else echo "FALSIFY $1: does not build (bad)"; head -5 /tmp/out.txt; BAD=1; fi
  cp /tmp/keep.go "$2"
}
mut composer providers/gcp/composer/composer.go 's/(func \(m \*Mock\) UpdateEnvironment\(.*?)out := e\.Clone\(\)/$1out := e/s'
mut vpcaccess providers/gcp/vpcaccess/vpcaccess.go 's/(func \(m \*Mock\) PatchConnector\(.*?)out := r\.Clone\(\)/$1out := r/s'
git diff --exit-code || BAD=1
exit $BAD
