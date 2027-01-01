package bedrockagentruntime_test

import (
	"io"
	"net/http"
)

// readOnlyBodyTransport hides the SDK request body's WriteTo method. The
// smithy body wrapper returns io.EOF from WriteTo once the SDK has closed it,
// and the SDK closes it the moment response headers arrive. An event-stream
// server answers straight away, so on a loaded machine net/http's write loop
// can still be on its trailing extra-bytes copy; it then fails with that EOF
// and tears down the connection under the live stream. Read returns a clean
// EOF after close, which net/http ignores.
type readOnlyBodyTransport struct{ http.RoundTripper }

func (t readOnlyBodyTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body == nil || r.Body == http.NoBody {
		return t.RoundTripper.RoundTrip(r)
	}

	r2 := r.Clone(r.Context())
	r2.Body = struct {
		io.Reader
		io.Closer
	}{r.Body, r.Body}

	return t.RoundTripper.RoundTrip(r2)
}
