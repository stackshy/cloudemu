set -e
go generate ./...
go run ./internal/compatgen
git status --short
git diff --exit-code
test -z "$(gofmt -l providers/oci providers/openshift server/oci server/openshift server/kubernetes server/serverkit services persist)"
python3 - <<'P'
p='server/serverkit/serverkit.go'; s=open(p).read()
a='if k8s != nil {\n\t\t\td.K8sAPI = k8s\n\t\t}'
assert a in s; open(p,'w').write(s.replace(a,'d.K8sAPI = k8s'))
P
if go test -count=1 -run '^TestOCIWithoutKubernetes$' ./server/serverkit; then echo "NOT RED"; exit 1; else echo RED-AS-EXPECTED; fi
git checkout server/serverkit/serverkit.go
