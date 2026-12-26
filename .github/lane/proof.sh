set -e
# expect_red <name> <test cmd...>: the command must fail as a test, not as a build.
expect_red() { n=$1; want=$2; shift 2; if "$@" > /tmp/$n.log 2>&1; then echo "NOT CAUGHT: $n"; cat /tmp/$n.log | tail -5; exit 1; fi
  grep -q "build failed" /tmp/$n.log && { tail -20 /tmp/$n.log; exit 1; }
  grep -q -- "$want" /tmp/$n.log || { tail -20 /tmp/$n.log; exit 1; }
  echo "RED as wanted: $n: $(grep -c "$want" /tmp/$n.log) lines"; grep -m2 "$want" /tmp/$n.log | cut -c1-260; }
R="go test -count=1 -run ^TestGuardEveryRouteNeedsAuth\$ ./server/serverkit"
python3 - <<'P'
p='server/gcp/authgate.go'; s=open(p).read(); a='	return p == "/$discovery/rest" ||'; assert a in s
open(p,'w').write(s.replace(a,'	return strings.HasPrefix(p, "/v1/projects/demo/locations/") || p == "/$discovery/rest" ||'))
P
expect_red gcp-exempt "want 401 or 403" $R; git checkout server/gcp/authgate.go
python3 - <<'P'
p='server/azure/azure.go'; s=open(p).read(); a='authGate, ops.poll,'; assert a in s
open(p,'w').write(s.replace(a,'ops.poll, authGate,'))
P
expect_red azure-poll "want 401 or 403" $R
expect_red azure-poll-sdk "want 401 InvalidAuthenticationToken" go test -count=1 -run '^TestUnknownOperationNeedsToken$' ./server/azure; git checkout server/azure/azure.go
python3 - <<'P'
p='server/kubernetes/authenticate.go'; s=open(p).read(); a='case !known && !present:'; assert a in s
open(p,'w').write(s.replace(a,'case !known && !present && uid == "":'))
P
expect_red k8s-unknown "want 401 or 403" $R; git checkout server/kubernetes/authenticate.go
python3 - <<'P'
p='server/serverkit/serverkit.go'; s=open(p).read(); a='	return servers, eps, nil\n'; assert s.count(a)==1
open(p,'w').write(s.replace(a,'	servers = append(servers, &httpServer{label: "extra", srv: &http.Server{Addr: "127.0.0.1:0", Handler: http.NotFoundHandler(), ReadHeaderTimeout: time.Second}})\n\n'+a))
P
expect_red extra-listener 'listener "extra"' go test -count=1 -run '^TestGuardServeListsEveryListener$' ./server/serverkit
go build -o /tmp/ce ./cmd/cloudemu
if timeout 60 /tmp/ce serve --providers aws --aws-port 58850 --k8s-port= > /tmp/serve.log 2>&1; then echo "serve started"; exit 1; fi
grep 'listener "extra"' /tmp/serve.log; git checkout server/serverkit/serverkit.go
