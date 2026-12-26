# Same test as the card, with the SDK client and the handler untouched: only
# the retryer, the connection states and a handler counter are observed.
export GOEXPERIMENT=nojsonv2
go version; nproc
cat > server/aws/elasticache/zz_repro_test.go <<'GO'
package elasticache_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/retry"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	awselasticache "github.com/aws/aws-sdk-go-v2/service/elasticache"

	"github.com/stackshy/cloudemu/v2"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

type tlog struct {
	mu sync.Mutex
	b  bytes.Buffer
	t0 time.Time
}

func (l *tlog) f(format string, a ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	fmt.Fprintf(&l.b, "%9.3fms "+format+"\n", append([]any{float64(time.Since(l.t0).Microseconds()) / 1000}, a...)...)
}

type retryer struct {
	aws.RetryerV2
	l       *tlog
	retried *bool
}

func (r retryer) IsErrorRetryable(err error) bool {
	ok := r.RetryerV2.IsErrorRetryable(err)
	r.l.f("RETRYER retryable=%v err=%v", ok, err)
	for e := err; e != nil; e = errors.Unwrap(e) {
		r.l.f("   chain %T", e)
	}
	if ok {
		*r.retried = true
	}
	return ok
}

func TestZZRepro(t *testing.T) {
	l := &tlog{t0: time.Now()}
	cloud := cloudemu.NewAWS()
	h := awsserver.New(awsserver.Drivers{ElastiCache: cloud.ElastiCache, EC2: cloud.EC2})
	ts := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		l.f("server start %s %s", r.RemoteAddr, r.Header.Get("Amz-Sdk-Request"))
		h.ServeHTTP(w, r)
		l.f("server end   %s action=%s ctx=%v", r.RemoteAddr, r.Form.Get("Action"), r.Context().Err())
	}))
	ts.Config.ConnState = func(c net.Conn, s http.ConnState) { l.f("conn %s %v", c.RemoteAddr(), s) }
	ts.Start()
	defer ts.Close()
	cfg, err := awsconfig.LoadDefaultConfig(context.Background(), awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test", "")))
	if err != nil {
		t.Fatal(err)
	}
	retried := false
	c := awselasticache.NewFromConfig(cfg, func(o *awselasticache.Options) {
		o.BaseEndpoint = aws.String(ts.URL)
		o.Retryer = retryer{retry.NewStandard(), l, &retried}
	})
	ctx := context.Background()
	step := func(name string, err error) {
		l.f("client done %s err=%v", name, err)
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	_, err = c.CreateCacheCluster(ctx, &awselasticache.CreateCacheClusterInput{CacheClusterId: aws.String("mc"), Engine: aws.String("memcached"), NumCacheNodes: aws.Int32(1)})
	step("create mc", err)
	_, err = c.ModifyCacheCluster(ctx, &awselasticache.ModifyCacheClusterInput{CacheClusterId: aws.String("mc"), NumCacheNodes: aws.Int32(2), ApplyImmediately: aws.Bool(true)})
	step("modify mc", err)
	_, err = c.RebootCacheCluster(ctx, &awselasticache.RebootCacheClusterInput{CacheClusterId: aws.String("mc"), CacheNodeIdsToReboot: []string{"0002"}})
	step("reboot mc", err)
	_, err = c.DescribeEvents(ctx, &awselasticache.DescribeEventsInput{SourceIdentifier: aws.String("mc")})
	step("events mc", err)
	_, err = c.CreateCacheCluster(ctx, &awselasticache.CreateCacheClusterInput{CacheClusterId: aws.String("big"), Engine: aws.String("memcached"), NumCacheNodes: aws.Int32(30)})
	step("create big", err)
	if retried || t.Failed() {
		fmt.Fprintf(os.Stderr, "REPRO\n%s\nENDREPRO\n", l.b.String())
		t.Errorf("the SDK retried")
	}
}
GO
go vet ./server/aws/elasticache
go test -race -c -o /tmp/ec.test ./server/aws/elasticache
# Variant: the whole XML answer in one write with its length.
python3 - <<'PY'
p='server/wire/awsquery/awsquery.go'
s=open(p).read()
a='''	w.Header().Set("Content-Type", "text/xml")
	w.WriteHeader(http.StatusOK)
	fmt.Fprint(w, xml.Header)

	_ = xml.NewEncoder(w).Encode(v)
'''
assert s.count(a)==1
s=s.replace(a,'''	w.Header().Set("Content-Type", "text/xml")
	b, _ := xml.Marshal(v)
	w.Header().Set("Content-Length", fmt.Sprint(len(xml.Header)+len(b)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(append([]byte(xml.Header), b...))
''')
open(p,'w').write(s)
PY
go test -race -c -o /tmp/ec1.test ./server/aws/elasticache
git checkout server/wire/awsquery/awsquery.go
# One round per binary under the same load; a failing test must not end the script.
round() {
  rm -f /tmp/stop
  for i in 1 2 3 4; do (while [ ! -e /tmp/stop ]; do :; done) & done
  pids=""
  for i in 1 2 3 4 5; do (cd server/aws/elasticache && $1 -test.run '^TestSDKDescribeEventsLifecycleAndPaging$' -test.count=300 > /tmp/$2-a$i.log 2>&1 || true) & pids="$pids $!"; done
  for i in 1 2 3 4 5; do (cd server/aws/elasticache && $1 -test.run '^TestZZRepro$' -test.count=300 > /tmp/$2-z$i.log 2>&1 || true) & pids="$pids $!"; done
  for p in $pids; do wait $p; done
  touch /tmp/stop
  for f in /tmp/$2-*.log; do echo "== $f fails: $(grep -c '^--- FAIL' $f || true) $(tail -1 $f)"; done
}
round /tmp/ec.test plain
grep -h 'RETRYER retryable=true' /tmp/plain-z*.log | sed 's/^ *[0-9.]*ms//; s/127.0.0.1:[0-9]*/ADDR/g' | sort | uniq -c | sort -rn | head -10 || true
awk '/^REPRO/{n++} n>0&&n<=3' /tmp/plain-z1.log | head -230 || true
round /tmp/ec1.test onewrite
