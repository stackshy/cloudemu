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

// MethodPost is the method most deliveries use.
const MethodPost = http.MethodPost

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

// Response is the answer. BodyErr is why Body is not all of it; a caller that
// needs only the status may ignore it.
type Response struct {
	Status  int
	Header  Header
	Body    []byte
	BodyErr error
}

// OK reports a 2xx status.
func (r Response) OK() bool {
	return r.Status >= http.StatusOK && r.Status < http.StatusMultipleChoices
}

// Retryable reports a status a sender may retry: 429 or a 5xx.
func (r Response) Retryable() bool {
	return r.Status == http.StatusTooManyRequests || r.Status >= http.StatusInternalServerError
}

// Client sends requests to user endpoints. Do parks the write scope of ctx for
// the round trip and the body read, so the caller holds no lock and its state is
// consistent. Its error means no answer came.
type Client interface {
	Do(ctx context.Context, r Request) (Response, error)
}

// Option changes the client New returns.
type Option func(*client)

// WithoutRedirects returns a redirect answer as it is instead of following it.
func WithoutRedirects() Option {
	return func(c *client) {
		c.http.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	}
}

// WithMaxResponseBytes keeps at most n bytes of a body and drops the rest.
func WithMaxResponseBytes(n int64) Option {
	return func(c *client) { c.maxBody = n }
}

// maxResponseBytes is how much of a body a client keeps by default: callers
// that only look at the status need none of it.
const maxResponseBytes = 1 << 20

type client struct {
	http    http.Client
	maxBody int64
}

// New returns a Client whose requests, body included, end after timeout; 0
// leaves that to ctx.
func New(timeout time.Duration, opts ...Option) Client {
	c := &client{http: http.Client{Timeout: timeout}, maxBody: maxResponseBytes}
	for _, o := range opts {
		o(c)
	}

	return c
}

func (c *client) Do(ctx context.Context, r Request) (Response, error) {
	req, err := http.NewRequestWithContext(ctx, r.Method, r.URL, bytes.NewReader(r.Body))
	if err != nil {
		return Response{}, err
	}

	if r.Header != nil {
		req.Header = http.Header(r.Header)
	}

	resume := snapshot.Park(ctx)
	defer resume()

	resp, err := c.http.Do(req)
	if err != nil {
		return Response{}, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, c.maxBody))

	return Response{Status: resp.StatusCode, Header: Header(resp.Header), Body: body, BodyErr: err}, nil
}
