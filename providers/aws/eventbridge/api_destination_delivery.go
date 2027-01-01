package eventbridge

import (
	"context"
	"encoding/json"
	"errors"
	"net/textproto"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/outbound"
	"github.com/stackshy/cloudemu/v2/internal/recursionguard"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/eventbus/driver"
)

const (
	// apiDestinationTimeout is how long EventBridge waits for an API
	// destination to answer before it times the request out.
	apiDestinationTimeout = 5 * time.Second

	// defaultAPIDestinationRetries is how many times a failed API destination
	// call is retried when the target's RetryPolicy does not say. Real
	// EventBridge defaults to 185 attempts spread over 24 hours; the emulator
	// uses a small default and honors an explicit MaximumRetryAttempts as given.
	defaultAPIDestinationRetries = 2

	// maxRetryAfter caps how long an endpoint's Retry-After can delay the next
	// attempt, and maxRetryWindow caps how long one delivery keeps retrying, so
	// a background delivery always ends in bounded time.
	maxRetryAfter  = 5 * time.Second
	maxRetryWindow = 30 * time.Second

	// maxAPIDestinationDeliveries is how many API destination deliveries may
	// be in flight at once per provider. Deliveries past it wait in the queue.
	maxAPIDestinationDeliveries = 64

	// defaultMaxEventAge is how long EventBridge keeps retrying an event when
	// the RetryPolicy does not set MaximumEventAgeInSeconds.
	defaultMaxEventAge = 24 * time.Hour

	retryBaseDelay = 50 * time.Millisecond
	retryMaxDelay  = time.Second

	// The statuses other than 429 and 5xx that EventBridge retries.
	statusUnauthorized      = 401
	statusProxyAuthRequired = 407
	statusConflict          = 409

	apiDestinationUserAgent = "Amazon/EventBridge/ApiDestinations"
	apiDestinationRange     = "bytes=0-1048575"
	apiDestinationEncoding  = "gzip,deflate"
	apiDestinationConn      = "close"
	defaultContentType      = "application/json; charset=utf-8"
)

// SetHTTPClient wires the client API destination targets call out with. The
// default has EventBridge's 5-second timeout and does not follow redirects.
func (m *Mock) SetHTTPClient(c outbound.Client) { m.httpClient = c }

// removedHeaders are the headers EventBridge strips from every API destination
// request, whatever the connection or target sets. User-Agent and Range are
// among them because EventBridge sets its own values.
func removedHeaders() map[string]bool {
	names := []string{
		"A-IM", "Accept-Charset", "Accept-Datetime", "Accept-Encoding", "Cache-Control", "Connection",
		"Content-Encoding", "Content-Length", "Content-MD5", "Date", "Expect", "Forwarded", "From", "Host",
		"HTTP2-Settings", "If-Match", "If-Modified-Since", "If-None-Match", "If-Range", "If-Unmodified-Since",
		"Max-Forwards", "Origin", "Pragma", "Proxy-Authorization", "Range", "Referer", "TE", "Trailer",
		"Transfer-Encoding", "User-Agent", "Upgrade", "Via", "Warning",
	}

	out := make(map[string]bool, len(names))
	for _, n := range names {
		out[textproto.CanonicalMIMEHeaderKey(n)] = true
	}

	return out
}

// targetHTTPParameters is a target's HttpParameters block.
type targetHTTPParameters struct {
	PathParameterValues   []string          `json:"PathParameterValues"`
	HeaderParameters      map[string]string `json:"HeaderParameters"`
	QueryStringParameters map[string]string `json:"QueryStringParameters"`
}

// retryPolicy is a target's RetryPolicy block.
type retryPolicy struct {
	MaximumRetryAttempts     *int `json:"MaximumRetryAttempts"`
	MaximumEventAgeInSeconds *int `json:"MaximumEventAgeInSeconds"`
}

func parseHTTPParameters(raw string) targetHTTPParameters {
	var p targetHTTPParameters
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &p)
	}

	return p
}

// retryLimits returns how many retries a failed call gets and the time after
// which no further retry is made: the RetryPolicy's event age, but
// never more than maxRetryWindow from start.
func retryLimits(raw string, start time.Time) (retries int, deadline time.Time) {
	var p retryPolicy
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &p)
	}

	retries = defaultAPIDestinationRetries
	if p.MaximumRetryAttempts != nil {
		retries = *p.MaximumRetryAttempts
	}

	age := defaultMaxEventAge
	if p.MaximumEventAgeInSeconds != nil {
		age = time.Duration(*p.MaximumEventAgeInSeconds) * time.Second
	}

	return retries, start.Add(min(age, maxRetryWindow))
}

// destinationCall is everything one API destination request is built from: a
// copy of the destination and its connection, taken so no store lock is held
// while the request is in flight.
type destinationCall struct {
	dest   driver.APIDestination
	conn   driver.Connection
	params targetHTTPParameters
	body   string
}

// resolveDestinationCall looks up the API destination a target ARN names and
// its connection. It fails when either is missing or the connection is not
// authorized, which leaves the destination INACTIVE.
func (m *Mock) resolveDestinationCall(t *driver.Target, body string) (*destinationCall, bool) {
	name := t.ARN[strings.Index(t.ARN, ":api-destination/")+len(":api-destination/"):]
	if slash := strings.Index(name, "/"); slash != -1 {
		name = name[:slash]
	}

	dest, ok := m.apiDestinations.Get(name)
	if !ok || !strings.HasPrefix(t.ARN, dest.ARN) {
		return nil, false
	}

	cd, ok := m.settleConnection(connectionNameFromARN(dest.ConnectionARN))
	if !ok || cd.Info.ARN != dest.ConnectionARN || cd.Info.State != connStateAuthorized {
		return nil, false
	}

	return &destinationCall{dest: dest, conn: cd.Info, params: parseHTTPParameters(t.HTTPParameters), body: body}, true
}

func isAPIDestination(arn string) bool {
	return strings.Contains(arn, ":api-destination/")
}

// deliverAPIDestination calls an API destination target in the background,
// as EventBridge delivers after PutEvents has returned. The call runs on the
// provider's delivery pool, so it ends when the provider closes on a reset or
// shutdown; rate-limit waits, retries and the dead-letter send happen there,
// with no lock held. When the queue is full the event is not delivered and
// counts as a failed invocation, with its dead-letter send, as on EventBridge.
func (m *Mock) deliverAPIDestination(ctx context.Context, ruleName string, t *driver.Target, busName, body string, envelope []byte) {
	depth := recursionguard.Depth(ctx)
	target := *t // the job outlives the caller's rule copy

	queued := m.deliveries.Submit(func(poolCtx context.Context) {
		dctx := recursionguard.WithDepth(poolCtx, depth)

		if !m.dispatchAPIDestination(dctx, &target, body) && dctx.Err() == nil {
			m.deadLetter(dctx, ruleName, &target, busName, envelope)
		}
	})
	if !queued {
		m.deadLetter(ctx, ruleName, &target, busName, envelope)
	}
}

// Close stops the API destination deliveries: queued ones are dropped and
// the ones in flight are canceled.
func (m *Mock) Close() error {
	return m.deliveries.Close()
}

// sleep waits for d on the clock, with the job's write scope parked, and
// reports false when ctx ends first.
func (m *Mock) sleep(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}

	unpark := snapshot.Park(ctx)
	defer unpark()

	select {
	case <-m.opts.Clock.After(d):
		return true
	case <-ctx.Done():
		return false
	}
}

// dispatchAPIDestination calls the HTTP endpoint of an API destination target,
// retrying per the target's RetryPolicy on the status codes EventBridge retries
// (401, 407, 409, 429 and 5xx) and on timeouts. It reports whether the call
// succeeded; a failure goes to the target's dead-letter queue.
func (m *Mock) dispatchAPIDestination(ctx context.Context, t *driver.Target, body string) bool {
	call, ok := m.resolveDestinationCall(t, body)
	if !ok {
		return false
	}

	retries, deadline := retryLimits(t.RetryPolicy, m.opts.Clock.Now())

	for attempt := 0; ; attempt++ {
		delivered, retry, retryAfter := m.callOnce(ctx, call)
		if delivered {
			return true
		}

		if !retry || attempt >= retries {
			return false
		}

		delay := retryDelay(attempt, retryAfter)
		if m.opts.Clock.Now().Add(delay).After(deadline) || !m.sleep(ctx, delay) {
			return false
		}
	}
}

// callOnce makes one rate-limited call and reports whether it delivered the
// event, whether a failure may be retried, and the endpoint's Retry-After. A
// 401 or 407 drops the cached OAuth token so a retry fetches a fresh one.
func (m *Mock) callOnce(ctx context.Context, call *destinationCall) (delivered, retry bool, retryAfter time.Duration) {
	wait := m.limiter.reserve(call.dest.ARN, call.dest.InvocationRateLimitPerSecond, m.opts.Clock.Now())
	if !m.sleep(ctx, wait) {
		return false, false, 0
	}

	resp, err := m.sendToDestination(ctx, call)
	if err == nil && resp.OK() {
		return true, false, 0
	}

	if resp.Status == statusUnauthorized || resp.Status == statusProxyAuthRequired {
		m.tokens.forget(call.conn.ARN)
	}

	// Negative when the endpoint asked for no retry, zero when it said nothing.
	retryAfter = parseRetryAfter(resp.Header.Get("Retry-After"))

	return false, shouldRetry(resp, retryAfter, err), retryAfter
}

// shouldRetry reports whether a failed call may be retried: not when no OAuth
// token could be had, not when the endpoint sent a negative Retry-After, and
// otherwise only for the outcomes EventBridge retries.
func shouldRetry(resp outbound.Response, retryAfter time.Duration, err error) bool {
	if errors.Is(err, errOAuthFailed) || retryAfter < 0 {
		return false
	}

	return err != nil || retryable(resp)
}

// retryable reports whether EventBridge retries a call that got this answer.
func retryable(resp outbound.Response) bool {
	switch resp.Status {
	case statusUnauthorized, statusProxyAuthRequired, statusConflict:
		return true
	default:
		return resp.Retryable()
	}
}

// retryDelay is the wait before retry number attempt+1: an exponential backoff
// capped at retryMaxDelay, or the endpoint's Retry-After (capped at
// maxRetryAfter) when that is longer, as EventBridge picks the more
// conservative of the two.
func retryDelay(attempt int, retryAfter time.Duration) time.Duration {
	const maxShift = 5

	backoff := min(retryBaseDelay<<min(attempt, maxShift), retryMaxDelay)

	return max(backoff, min(retryAfter, maxRetryAfter))
}

// sendToDestination makes one request, the token request before it included, and
// returns the answer.
func (m *Mock) sendToDestination(ctx context.Context, call *destinationCall) (outbound.Response, error) {
	ctx, cancel := context.WithTimeout(ctx, apiDestinationTimeout)
	defer cancel()

	req, err := m.buildDestinationRequest(ctx, call)
	if err != nil {
		return outbound.Response{}, err
	}

	return m.httpClient.Do(ctx, req)
}

func parseRetryAfter(v string) time.Duration {
	if v == "" {
		return 0
	}

	secs, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil {
		return 0
	}

	return time.Duration(secs) * time.Second
}

// buildDestinationRequest renders the HTTP request for one call: the endpoint
// with "*" path parameters filled in, the target's then the connection's query
// and header parameters (the connection wins on a clash), the connection's
// authorization, and the shaped event as the body.
func (m *Mock) buildDestinationRequest(ctx context.Context, call *destinationCall) (outbound.Request, error) {
	target, err := url.Parse(fillPathParameters(call.dest.InvocationEndpoint, call.params.PathParameterValues))
	if err != nil {
		return outbound.Request{}, err
	}

	inv := call.conn.AuthParameters.InvocationHTTPParameters

	query := target.Query()
	for k, v := range call.params.QueryStringParameters {
		query.Set(k, v)
	}

	if inv != nil {
		for _, p := range inv.QueryStringParameters {
			query.Set(p.Key, p.Value)
		}
	}

	target.RawQuery = query.Encode()

	req := outbound.Request{Method: call.dest.HTTPMethod, URL: target.String(), Header: outbound.Header{}}
	if req.Method != httpGET && req.Method != httpHEAD {
		req.Body = []byte(mergeBodyParameters(call.body, inv))
	}

	applyHeaders(req.Header, call.params.HeaderParameters, inv)

	if err := m.authorizeRequest(ctx, req.Header, &call.conn); err != nil {
		return outbound.Request{}, err
	}

	return req, nil
}

// fillPathParameters replaces each "*" in endpoint, in order, with the next
// PathParameterValues entry.
func fillPathParameters(endpoint string, values []string) string {
	for _, v := range values {
		idx := strings.Index(endpoint, "*")
		if idx == -1 {
			break
		}

		endpoint = endpoint[:idx] + url.PathEscape(v) + endpoint[idx+1:]
	}

	return endpoint
}

// applyHeaders sets the target's headers, then the connection's (which win on
// a clash), drops the headers EventBridge removes, and adds EventBridge's own
// fixed User-Agent, Range, Accept-Encoding and Connection headers.
func applyHeaders(h outbound.Header, target map[string]string, inv *driver.ConnectionHTTPParameters) {
	removed := removedHeaders()

	set := func(k, v string) {
		if !removed[textproto.CanonicalMIMEHeaderKey(k)] {
			h.Set(k, v)
		}
	}

	for k, v := range target {
		set(k, v)
	}

	if inv != nil {
		for _, p := range inv.HeaderParameters {
			set(p.Key, p.Value)
		}
	}

	if h.Get("Content-Type") == "" {
		h.Set("Content-Type", defaultContentType)
	}

	h.Set("User-Agent", apiDestinationUserAgent)
	h.Set("Range", apiDestinationRange)
	h.Set("Accept-Encoding", apiDestinationEncoding)
	h.Set("Connection", apiDestinationConn)
}

// mergeBodyParameters adds the connection's body parameters to a JSON object
// body. Any other body is sent as it is.
func mergeBodyParameters(body string, inv *driver.ConnectionHTTPParameters) string {
	if inv == nil || len(inv.BodyParameters) == 0 {
		return body
	}

	var obj map[string]any
	if json.Unmarshal([]byte(body), &obj) != nil || obj == nil {
		return body
	}

	for _, p := range inv.BodyParameters {
		obj[p.Key] = p.Value
	}

	out, err := json.Marshal(obj)
	if err != nil {
		return body
	}

	return string(out)
}

// authorizeRequest adds the connection's credentials: Basic auth, the API key
// header, or an OAuth bearer token.
func (m *Mock) authorizeRequest(ctx context.Context, h outbound.Header, conn *driver.Connection) error {
	ap := &conn.AuthParameters

	switch {
	case ap.Basic != nil:
		h.SetBasicAuth(ap.Basic.Username, ap.Basic.Password)
	case ap.APIKey != nil:
		h.Set(ap.APIKey.APIKeyName, ap.APIKey.APIKeyValue)
	case ap.OAuth != nil:
		token, err := m.oauthToken(ctx, conn)
		if err != nil {
			return err
		}

		h.Set("Authorization", "Bearer "+token)
	}

	return nil
}

// rateLimiter spaces API destination calls so each destination gets at most its
// InvocationRateLimitPerSecond calls in any one-second window. A caller that
// finds the window full reserves a slot in the next one and waits for it, with
// no lock held while it waits.
type rateLimiter struct {
	mu      sync.Mutex
	windows map[string]*rateWindow
}

type rateWindow struct {
	start time.Time
	count int
}

// reserve claims a call slot for key and returns how long to wait before using it.
func (l *rateLimiter) reserve(key string, perSecond int, now time.Time) time.Duration {
	if perSecond <= 0 {
		return 0
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if l.windows == nil {
		l.windows = map[string]*rateWindow{}
	}

	w, ok := l.windows[key]
	if !ok || now.Sub(w.start) >= time.Second {
		w = &rateWindow{start: now}
		l.windows[key] = w
	}

	if w.count >= perSecond {
		w.start = w.start.Add(time.Second)
		w.count = 0
	}

	w.count++

	return max(w.start.Sub(now), 0)
}
