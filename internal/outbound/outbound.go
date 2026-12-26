// Package outbound is the one client for requests that leave the process:
// webhooks, push endpoints, API backends and admission webhooks. The endpoint
// may take its time, so a request parks the write scope of its ctx and never
// holds up a snapshot or a reset. Its types come without net/http, which
// providers do not import.
package outbound

import (
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"net/textproto"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

// Header holds header values by name. Names are sent as they are written in
// the map; Set and Get use the canonical form.
type Header map[string][]string

// Set replaces the values of name.
func (h Header) Set(name, value string) { textproto.MIMEHeader(h).Set(name, value) }

// Get returns the first value of name, or "".
func (h Header) Get(name string) string { return textproto.MIMEHeader(h).Get(name) }

// SetBasicAuth sets the Authorization header to HTTP Basic credentials.
func (h Header) SetBasicAuth(user, password string) {
	h.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(user+":"+password)))
}

// Request is one request to a user's endpoint. An empty Method is a GET.
type Request struct {
	Method, URL string
	Header      Header
	Body        []byte
}

// Response is the answer with its body read.
type Response struct {
	Status int
	Header Header
	Body   []byte
}

// OK reports a 2xx status.
func (r *Response) OK() bool {
	return r.Status >= http.StatusOK && r.Status < http.StatusMultipleChoices
}

// Client sends requests to user endpoints. Do parks the write scope of ctx for
// the round trip and the body read, so the caller holds no lock and its state is
// consistent. When the answer starts but its body can't be read, Do returns
// what it has of the answer with the error.
type Client interface {
	Do(ctx context.Context, r *Request) (*Response, error)
}

// Option changes the client New returns.
type Option func(*client)

// WithoutRedirects returns a redirect answer as it is instead of following it.
func WithoutRedirects() Option {
	return func(c *client) {
		c.http.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	}
}

// WithMaxResponseBytes reads at most n bytes of a body and drops the rest.
func WithMaxResponseBytes(n int64) Option {
	return func(c *client) { c.maxBody = n }
}

// WithTransport sends the requests through rt, for an endpoint whose
// certificate the default transport does not trust.
func WithTransport(rt http.RoundTripper) Option {
	return func(c *client) { c.http.Transport = rt }
}

type client struct {
	http    http.Client
	maxBody int64 // 0 reads all of it
}

// New returns a Client whose requests, body included, end after timeout; 0
// leaves that to ctx.
func New(timeout time.Duration, opts ...Option) Client {
	c := &client{http: http.Client{Timeout: timeout}}
	for _, o := range opts {
		o(c)
	}

	return c
}

func (c *client) Do(ctx context.Context, r *Request) (*Response, error) {
	var body io.Reader
	if r.Body != nil {
		body = bytes.NewReader(r.Body)
	}

	req, err := http.NewRequestWithContext(ctx, r.Method, r.URL, body)
	if err != nil {
		return nil, err
	}

	if r.Header != nil {
		req.Header = http.Header(r.Header)
	}

	defer snapshot.Park(ctx)()

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var in io.Reader = resp.Body
	if c.maxBody > 0 {
		in = io.LimitReader(in, c.maxBody)
	}

	data, err := io.ReadAll(in)

	return &Response{Status: resp.StatusCode, Header: Header(resp.Header), Body: data}, err
}
