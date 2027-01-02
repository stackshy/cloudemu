package gcs

import (
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

const (
	encodingGzip         = "gzip"
	directiveNoTransform = "no-transform"
	gzipCheckBuffer      = 32 << 10
)

// servesDecompressed reports whether GCS answers a read of the object with
// decompressive transcoding: the object is stored with Content-Encoding gzip,
// the request does not accept gzip and the object's Cache-Control does not
// forbid it (https://docs.cloud.google.com/storage/docs/transcoding).
func servesDecompressed(r *http.Request, info *storagedriver.ObjectInfo) bool {
	return strings.EqualFold(info.ContentEncoding, encodingGzip) &&
		!listsToken(r.Header.Values("Accept-Encoding"), encodingGzip) &&
		!listsToken([]string{info.CacheControl}, directiveNoTransform)
}

// listsToken reports whether comma-separated header values name token, in any
// case. An entry with a zero quality value ("gzip;q=0") refuses the token.
func listsToken(values []string, token string) bool {
	for _, entry := range strings.Split(strings.Join(values, ","), ",") {
		name, params, _ := strings.Cut(entry, ";")
		if !strings.EqualFold(strings.TrimSpace(name), token) {
			continue
		}

		quality, hasQuality := strings.CutPrefix(strings.ToLower(strings.TrimSpace(params)), "q=")
		if q, err := strconv.ParseFloat(quality, 64); hasQuality && err == nil && q == 0 {
			return false
		}

		return true
	}

	return false
}

// setDecompressedHeaders writes the headers of a transcoded read, without those
// that describe the stored bytes: no Content-Encoding, no Content-Length and no
// Accept-Ranges, as a Range header is ignored.
func setDecompressedHeaders(w http.ResponseWriter, info *storagedriver.ObjectInfo) {
	w.Header().Set("Content-Type", info.ContentType)
	setObjectHeaders(w, info)
	w.Header().Del("Content-Encoding")
	w.Header().Del("Accept-Ranges")
}

// writeDecompressed answers a download with the decompressed object. It writes
// nothing and returns false when the data is not gzip, whatever the object's
// Content-Encoding says; GCS then serves the object as stored.
func writeDecompressed(w http.ResponseWriter, info *storagedriver.ObjectInfo, data []byte, head bool) bool {
	// The whole stream is checked before the status is sent, since a truncated
	// one only fails at its end.
	if !isGzip(data) {
		return false
	}

	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return false
	}

	defer zr.Close()

	setDecompressedHeaders(w, info)
	w.WriteHeader(http.StatusOK)

	if head {
		return true
	}

	// Sending the headers now keeps net/http from adding the Content-Length of a
	// short body.
	_ = http.NewResponseController(w).Flush()
	_, _ = io.Copy(w, zr) //nolint:gosec // G110: streamed to the client, never held in memory

	return true
}

// isGzip reports whether data decompresses to its end, without keeping the
// output.
func isGzip(data []byte) bool {
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return false
	}

	defer zr.Close()

	buf := make([]byte, gzipCheckBuffer)
	for err == nil {
		_, err = zr.Read(buf)
	}

	return errors.Is(err, io.EOF)
}

// decodeUploadBody unwraps an upload sent with gzip transport encoding, as
// gcloud storage cp --gzip-in-flight does: the header describes the request
// body only, and the object is stored uncompressed. gcloud counts uncompressed
// bytes in Content-Range, so this comes before any check of the body's length.
func decodeUploadBody(r *http.Request) {
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Content-Encoding")), encodingGzip) {
		r.Body = &gzipBody{ReadCloser: r.Body}
	}
}

// gzipBody opens the gzip stream on the first Read, so that a bad stream shows
// up as a read error where the body is read. An empty body reads as empty.
type gzipBody struct {
	io.ReadCloser
	zr *gzip.Reader
}

func (b *gzipBody) Read(p []byte) (n int, err error) {
	if b.zr == nil {
		b.zr, err = gzip.NewReader(b.ReadCloser)
	}

	if err == nil {
		n, err = b.zr.Read(p)
	}

	if err != nil && !errors.Is(err, io.EOF) {
		err = fmt.Errorf("decompressing the Content-Encoding: gzip body: %w", err)
	}

	return n, err
}
