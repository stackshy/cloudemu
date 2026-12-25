package server

import (
	"bytes"
	"errors"
	"io"
	"math"
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire"
)

// ErrBodyTooLarge means a request body is longer than the limit given to
// PeekBody.
var ErrBodyTooLarge = errors.New("server: request body too large")

// PeekBody returns the whole body of r when it is at most limit bytes, and
// puts the body back so the handler, and the SigV4 hash, read it again from
// the first byte. The bytes stay with the body: a second PeekBody of r, or of
// a clone made after the first, returns them without reading again. The
// caller must not change them. A longer body is put back whole and returns
// ErrBodyTooLarge.
func PeekBody(r *http.Request, limit int64) ([]byte, error) {
	if r.Body == nil || r.Body == http.NoBody {
		return nil, nil
	}

	if b, ok := r.Body.(*bufferedBody); ok {
		r.Body = b.rewound()

		if int64(len(b.data)) > limit {
			return nil, ErrBodyTooLarge
		}

		return b.data, nil
	}

	peekLimit := limit
	if peekLimit < math.MaxInt64 {
		// One byte past the limit tells a body of exactly limit bytes from a
		// longer one.
		peekLimit++
	}

	data, err := wire.PeekBody(r, peekLimit)
	if err != nil {
		return nil, err
	}

	if int64(len(data)) > limit {
		return nil, ErrBodyTooLarge
	}

	// The whole body is in data now; closing still closes the original.
	r.Body = &bufferedBody{Reader: bytes.NewReader(data), data: data, closer: r.Body}

	return data, nil
}

// bufferedBody is a request body read whole by PeekBody.
type bufferedBody struct {
	*bytes.Reader
	data   []byte
	closer io.Closer
}

// Close closes the original body.
func (b *bufferedBody) Close() error {
	return b.closer.Close()
}

// rewound returns a body that reads b's bytes from the start.
func (b *bufferedBody) rewound() *bufferedBody {
	return &bufferedBody{Reader: bytes.NewReader(b.data), data: b.data, closer: b.closer}
}
