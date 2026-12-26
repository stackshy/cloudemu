# The Real-user steps of ci.yml for one leg, with the contrib module testcontainers.
export CLOUDEMU_LEG=azure CLOUDEMU_HEAVY=1 CLOUDEMU_BIN=/tmp/cloudemu
A=/tmp/art; mkdir -p $A/realuser-azure-json $A/contrib-testcontainers-json; R=$PWD
go build -o /tmp/cloudemu ./cmd/cloudemu
go build -o /tmp/runcheck ./internal/servetest/runcheck
docker build -q -t cloudemu:ci .
docker build -q -f contrib/server/Dockerfile -t cloudemu-engines:ci .
CLOUDEMU_REQUIRE_TOOLS=aws,kubectl,az,gcloud go test -count=1 -json -timeout 20m ./cmd/cloudemu ./internal/servetest > $A/realuser-azure-json/binary.json || true
CLOUDEMU_IMAGE=cloudemu:ci CLOUDEMU_ENGINES_IMAGE=cloudemu-engines:ci CLOUDEMU_REQUIRE_TOOLS=docker,aws,kubectl,az,gcloud go test -count=1 -json -timeout 20m ./cmd/cloudemu ./internal/servetest > $A/realuser-azure-json/image.json || true
(cd contrib/terraform && CLOUDEMU_IMAGE=cloudemu:ci CLOUDEMU_REQUIRE_TOOLS=docker,tofu go test -count=1 -json -timeout 20m -run 'TestTerraformLifecycle/^(azure-core)$/serve/' . > $A/realuser-azure-json/terraform.json) || true
(cd contrib/testcontainers && go vet $(go list ./...) && env -u CLOUDEMU_LEG -u CLOUDEMU_HEAVY -u CLOUDEMU_BIN CLOUDEMU_TEST_IMAGE=cloudemu:ci go test -count=1 -json $(go list ./...) > $A/contrib-testcontainers-json/testcontainers.json) || true
bad=0
for f in $A/*/*.json; do
  k="$(basename "$(dirname "$f")")/$(basename "$f")"
  case "$k" in contrib-*) key="${k%-json/*}/all";; *) key="realuser-$(basename "$f" .json)/$CLOUDEMU_LEG";; esac
  echo "== $k"; /tmp/runcheck -rows "$key" "$f" | cut -c1-300 | grep -v '^unlisted row' || bad=1
  jq -crR 'fromjson? | select(.Action=="fail") | "FAILED \(.Package) \(.Test)"' "$f" | head -20
  jq -njrR '[inputs | fromjson? | objects] as $ev | ($ev | map(select(.Action == "fail") | [.Package, .Test])) as $failed | $ev[] | select(.Action == "build-output" or (.Action == "output" and ([.Package, .Test] | IN($failed[])))) | .Output' "$f" | tail -60 | cut -c1-400
  echo "@@ART $k $(jq -cR 'fromjson? | select((.Action|IN("pass","fail","skip")) or ((.Output//"")|contains("servetest-skip("))) | {Action,Package,Test,Output}' "$f" | gzip -9 | base64 -w0)"
done
exit $bad
