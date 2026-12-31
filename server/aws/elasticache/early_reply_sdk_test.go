package elasticache_test

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awselasticache "github.com/aws/aws-sdk-go-v2/service/elasticache"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

// earlyReplyTimeout ends a wait that a broken client would never finish.
const earlyReplyTimeout = 10 * time.Second

// earlyReply orders the steps of one request so that the reply reaches the
// client before its write of the request body returns, as it happens now and
// then on a busy machine with a server on the same host.
type earlyReply struct {
	bodyClosed chan struct{} // the SDK closed the request body
	written    chan struct{} // net/http is done with the request
	writeErr   error
	closeOnce  sync.Once
}

func (e *earlyReply) wait(ch <-chan struct{}) {
	select {
	case <-ch:
	case <-time.After(earlyReplyTimeout):
	}
}

// Do is the SDK's HTTP client: it reports the end of the request's write and
// the close of its body.
func (e *earlyReply) Do(r *http.Request) (*http.Response, error) {
	r.Body = &closeNotifyBody{ReadCloser: r.Body, WriterTo: r.Body.(io.WriterTo), e: e}
	trace := &httptrace.ClientTrace{WroteRequest: func(i httptrace.WroteRequestInfo) {
		e.writeErr = i.Err
		close(e.written)
	}}

	tr := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		c, err := (&net.Dialer{}).DialContext(ctx, network, addr)

		return &lateWriteConn{Conn: c, e: e}, err
	}}

	return (&http.Client{Transport: tr}).Do(r.WithContext(httptrace.WithClientTrace(r.Context(), trace)))
}

type closeNotifyBody struct {
	io.ReadCloser
	io.WriterTo
	e *earlyReply
}

func (b *closeNotifyBody) Close() error {
	err := b.ReadCloser.Close()
	b.e.closeOnce.Do(func() { close(b.e.bodyClosed) })

	return err
}

// lateWriteConn returns from the write of the request body only once the SDK
// has the reply.
type lateWriteConn struct {
	net.Conn
	e *earlyReply
}

func (c *lateWriteConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	if bytes.Contains(p, []byte("Action=")) {
		c.e.wait(c.e.bodyClosed)
	}

	return n, err
}

// TestSDKCreateWithEarlyReply creates a cluster whose reply arrives while the
// client still writes the request. The SDK must read that reply: one that
// drops the connection sends the create again and gets
// CacheClusterAlreadyExists for a cluster it has just made.
func TestSDKCreateWithEarlyReply(t *testing.T) {
	cloud := cloudemu.NewAWS()
	srv := awsserver.New(awsserver.Drivers{ElastiCache: cloud.ElastiCache})
	early := &earlyReply{bodyClosed: make(chan struct{}), written: make(chan struct{})}

	var calls atomic.Int32

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)

		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, r)

		w.WriteHeader(rec.Code)
		_ = http.NewResponseController(w).Flush()

		early.wait(early.written)

		_, _ = w.Write(rec.Body.Bytes())
	}))
	t.Cleanup(ts.Close)

	client := awselasticache.New(awselasticache.Options{
		Region:       "us-east-1",
		BaseEndpoint: aws.String(ts.URL),
		Credentials:  sdkconfig.AWS("", "", "test", "test", "").Credentials,
		HTTPClient:   early,
		Retryer:      aws.NopRetryer{},
	})

	out, err := client.CreateCacheCluster(t.Context(), &awselasticache.CreateCacheClusterInput{
		CacheClusterId: aws.String("early"), Engine: aws.String("memcached"), NumCacheNodes: aws.Int32(1),
	})
	require.NoError(t, early.writeErr, "the request was written in full")
	require.NoError(t, err)
	require.Equal(t, "early", aws.ToString(out.CacheCluster.CacheClusterId))
	require.Equal(t, int32(1), calls.Load())
}
