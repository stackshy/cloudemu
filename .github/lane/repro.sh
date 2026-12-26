set -u
export GOEXPERIMENT=nojsonv2
cat > server/aws/elasticache/zz_repro_test.go <<'GO'
package elasticache_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	awselasticache "github.com/aws/aws-sdk-go-v2/service/elasticache"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"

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
	fmt.Fprintf(&l.b, "%8.3fms "+format+"\n", append([]any{float64(time.Since(l.t0).Microseconds()) / 1000}, a...)...)
}

type rt struct {
	in http.RoundTripper
	l  *tlog
}

func (r rt) RoundTrip(req *http.Request) (*http.Response, error) {
	l := r.l
	ctx := httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{
		GotConn: func(i httptrace.GotConnInfo) { l.f("client got conn %s reused=%v idle=%v", i.Conn.LocalAddr(), i.Reused, i.IdleTime) },
		WroteRequest: func(i httptrace.WroteRequestInfo) { l.f("client wrote request err=%v", i.Err) },
		GotFirstResponseByte: func() { l.f("client first byte") },
		PutIdleConn: func(err error) { l.f("client put idle err=%v", err) },
	})
	l.f("client send attempt=%q", req.Header.Get("Amz-Sdk-Request"))
	resp, err := r.in.RoundTrip(req.WithContext(ctx))
	if err != nil {
		var op *net.OpError
		l.f("client ERROR %T %v op=%v", err, err, errors.As(err, &op))
		return resp, err
	}
	b, rerr := io.ReadAll(resp.Body)
	resp.Body.Close()
	l.f("client response %d %d bytes readerr=%v", resp.StatusCode, len(b), rerr)
	if resp.StatusCode != 200 { l.f("body %s", b) }
	resp.Body = io.NopCloser(bytes.NewReader(b))
	return resp, nil
}

func TestZZRepro(t *testing.T) {
	l := &tlog{t0: time.Now()}
	cloud := cloudemu.NewAWS()
	h := awsserver.New(awsserver.Drivers{ElastiCache: cloud.ElastiCache})
	calls := 0
	ts := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		rec := httptest.NewRecorder()
		l.f("server handler start %s len=%d", r.RemoteAddr, r.ContentLength)
		h.ServeHTTP(rec, r)
		for k, v := range rec.Header() { w.Header()[k] = v }
		w.WriteHeader(rec.Code)
		_, err := w.Write(rec.Body.Bytes())
		l.f("server handler end %d hdr=%v err=%v", rec.Code, rec.Header(), err)
	}))
	ts.Config.ConnState = func(c net.Conn, s http.ConnState) { l.f("server conn %s %v", c.RemoteAddr(), s) }
	ts.Start()
	defer ts.Close()
	cfg, err := awsconfig.LoadDefaultConfig(context.Background(), awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test", "")))
	if err != nil { t.Fatal(err) }
	base := awshttp.NewBuildableClient()
	c := awselasticache.NewFromConfig(cfg, func(o *awselasticache.Options) {
		o.BaseEndpoint = aws.String(ts.URL)
		o.HTTPClient = &http.Client{Transport: rt{base.GetTransport(), l}}
	})
	ctx := context.Background()
	n := 0
	for i := range 12 {
		id := fmt.Sprintf("c%d", i)
		if _, err := c.CreateCacheCluster(ctx, &awselasticache.CreateCacheClusterInput{CacheClusterId: aws.String(id), Engine: aws.String("memcached"), NumCacheNodes: aws.Int32(30)}); err != nil { t.Errorf("create %s: %v", id, err) }
		n++
		if _, err := c.DescribeEvents(ctx, &awselasticache.DescribeEventsInput{SourceIdentifier: aws.String(id)}); err != nil { t.Error(err) }
		n++
	}
	if calls != n || t.Failed() {
		fmt.Fprintf(os.Stderr, "REPRO calls=%d want=%d\n%s\n", calls, n, l.b.String())
		t.Errorf("handler ran %d times for %d calls", calls, n)
	}
}
GO
go vet ./server/aws/elasticache || exit 1
go test -race -c -o /tmp/ec.test ./server/aws/elasticache || exit 1
nproc
for i in 1 2 3 4; do (while [ ! -e /tmp/stop ]; do :; done) & done
cd server/aws/elasticache
pids=""
for i in 1 2 3 4 5 6; do /tmp/ec.test -test.run '^TestSDKDescribeEventsLifecycleAndPaging$' -test.count=500 > /tmp/a$i.log 2>&1 & pids="$pids $!"; done
for i in 1 2 3 4; do /tmp/ec.test -test.run '^TestZZRepro$' -test.count=250 > /tmp/z$i.log 2>&1 & pids="$pids $!"; done
rc=0; for p in $pids; do wait $p || rc=1; done
touch /tmp/stop
for f in /tmp/a?.log /tmp/z?.log; do echo "== $f fails: $(grep -c '^--- FAIL' $f)"; tail -1 $f; done
grep -h -m3 -B2 -A8 'Error Trace' /tmp/a?.log | head -60
grep -h -A60 'REPRO' /tmp/z?.log | head -260
exit $rc
