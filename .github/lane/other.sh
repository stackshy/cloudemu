# The Real-user steps of ci.yml for one leg, with the contrib module dockerengine.
export CLOUDEMU_LEG=other CLOUDEMU_HEAVY=1 CLOUDEMU_BIN=/tmp/cloudemu
A=/tmp/art; mkdir -p $A/realuser-other-json $A/contrib-dockerengine-json; R=$PWD
go build -o /tmp/cloudemu ./cmd/cloudemu
go build -o /tmp/runcheck ./internal/servetest/runcheck
docker build -q -t cloudemu:ci .
docker build -q -f contrib/server/Dockerfile -t cloudemu-engines:ci .
CLOUDEMU_REQUIRE_TOOLS=aws,kubectl,az,gcloud go test -count=1 -json -timeout 20m ./cmd/cloudemu ./internal/servetest > $A/realuser-other-json/binary.json || true
CLOUDEMU_IMAGE=cloudemu:ci CLOUDEMU_ENGINES_IMAGE=cloudemu-engines:ci CLOUDEMU_REQUIRE_TOOLS=docker,aws,kubectl,az,gcloud go test -count=1 -json -timeout 20m ./cmd/cloudemu ./internal/servetest > $A/realuser-other-json/image.json || true
(cd contrib/terraform && CLOUDEMU_IMAGE=cloudemu:ci CLOUDEMU_REQUIRE_TOOLS=docker,tofu go test -count=1 -json -timeout 20m -run 'TestTerraformLifecycle/^(k8s-core|oci-core)$/serve/' . > $A/realuser-other-json/terraform.json) || true
(cd contrib/dockerengine && go vet $(go list ./...) && env -u CLOUDEMU_LEG -u CLOUDEMU_HEAVY -u CLOUDEMU_BIN CLOUDEMU_TEST_IMAGE=cloudemu:ci go test -count=1 -json $(go list ./...) > $A/contrib-dockerengine-json/dockerengine.json) || true
(cd contrib/server && go test -count=1 -json -timeout 20m -run 'TestRDSEmbeddedPostgresRoundTrip' . > $A/realuser-other-json/engine.json) || true
curl -sSfL -o /tmp/oc.tar.gz https://mirror.openshift.com/pub/openshift-v4/x86_64/clients/ocp/4.17.10/openshift-client-linux-4.17.10.tar.gz
echo "d826c272dff763ffe9f3162f149cc9cb09b8a486c55e6c59cb987b0501218974  /tmp/oc.tar.gz" | sha256sum -c -
mkdir -p /tmp/oc && tar -xzf /tmp/oc.tar.gz -C /tmp/oc oc
PATH=/tmp/oc:$PATH CLOUDEMU_REQUIRE_TOOLS=kubectl,oc go test -count=1 -json -tags kubectl -timeout 10m -run '^(TestKubectl.*|TestOpenShift_OcLoginE2E)$' ./server/kubernetes > $A/realuser-other-json/kubectl.json || true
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
