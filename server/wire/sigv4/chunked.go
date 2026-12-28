package sigv4

import (
	"bufio"
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"hash"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
)

// An aws-chunked body carries the object in chunks, each with a size line that
// may hold a signature, and then the trailing headers.
// https://docs.aws.amazon.com/AmazonS3/latest/API/sigv4-streaming.html
const (
	chunkedEncoding  = "aws-chunked"
	streamingPrefix  = "STREAMING-"
	streamingSigned  = "STREAMING-AWS4-HMAC-SHA256-PAYLOAD"
	streamingTrailer = streamingSigned + "-TRAILER"

	chunkSignature   = "chunk-signature="
	trailerSignature = "x-amz-trailer-signature"
)

var (
	errChunkedBody    = errors.New("malformed aws-chunked body")
	errChunkedLength  = errors.New("the aws-chunked body does not have the length of X-Amz-Decoded-Content-Length")
	errChunkSignature = errors.New("chunk signature does not match")
)

// DecodeChunked returns r with the object as its body when r is sent as
// aws-chunked, without that word in Content-Encoding. Any other request is
// returned as it is. Reading the body fails when it is malformed or does not
// have the length of X-Amz-Decoded-Content-Length. Signatures are for Verify.
func DecodeChunked(r *http.Request) *http.Request {
	encodings, chunked := withoutChunked(r.Header.Values("Content-Encoding"))
	if r.Body == nil || !chunked && !strings.HasPrefix(r.Header.Get("X-Amz-Content-Sha256"), streamingPrefix) {
		return r
	}

	body := &chunkReader{src: bufio.NewReader(r.Body), closer: r.Body, want: -1}

	if v := r.Header.Get("X-Amz-Decoded-Content-Length"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			body.err = errChunkedLength
		}

		body.want = n
	}

	out := r.Clone(r.Context())
	out.Body, out.ContentLength = body, body.want

	out.Header.Del("Content-Encoding")

	if encodings != "" {
		out.Header.Set("Content-Encoding", encodings)
	}

	return out
}

// withoutChunked joins the encodings other than aws-chunked, and reports
// whether that was one of them.
func withoutChunked(headers []string) (rest string, chunked bool) {
	var others []string

	for name := range strings.SplitSeq(strings.Join(headers, ","), ",") {
		switch name = strings.TrimSpace(name); {
		case strings.EqualFold(name, chunkedEncoding):
			chunked = true
		case name != "":
			others = append(others, name)
		}
	}

	return strings.Join(others, ","), chunked
}

// chunkReader reads the object out of an aws-chunked body.
type chunkReader struct {
	src    *bufio.Reader
	closer io.Closer
	want   int64 // length of the object, -1 when the client didn't say

	signer *chunkSigner // nil leaves the signatures unchecked

	left      int64 // of the current chunk
	inChunk   bool
	signature string // of the current chunk
	read      int64
	err       error
}

func (c *chunkReader) Close() error { return c.closer.Close() }

func (c *chunkReader) Read(p []byte) (int, error) {
	for c.err == nil && c.left == 0 {
		c.err = c.nextChunk()
	}

	if c.err != nil || len(p) == 0 {
		return 0, c.err
	}

	n, err := c.src.Read(p[:min(int64(len(p)), c.left)])
	c.left -= int64(n)
	c.read += int64(n)

	if c.signer != nil {
		c.signer.data.Write(p[:n])
	}

	if err != nil {
		c.err = errChunkedBody
	}

	return n, c.err
}

// nextChunk ends the current chunk and reads the size line of the next one. It
// returns io.EOF after the last one, whose size is 0.
func (c *chunkReader) nextChunk() error {
	if c.inChunk {
		if end, err := c.line(); err != nil || end != "" {
			return errChunkedBody
		}

		if err := c.signer.checkChunk(c.signature); err != nil {
			return err
		}
	}

	line, err := c.line()
	if err != nil {
		return err
	}

	size, extension, _ := strings.Cut(line, ";")

	n, err := strconv.ParseUint(strings.TrimSpace(size), 16, 63)
	if err != nil {
		return errChunkedBody
	}

	c.left, c.inChunk = int64(n), true
	c.signature = strings.TrimPrefix(strings.TrimSpace(extension), chunkSignature)

	if n > 0 {
		return nil
	}

	if err := c.signer.checkChunk(c.signature); err != nil {
		return err
	}

	return c.finish()
}

// finish reads the trailing headers and checks what is known only at the end.
func (c *chunkReader) finish() error {
	trailers, signature, err := c.trailers()
	if err != nil {
		return err
	}

	if err := c.signer.checkTrailers(trailers, signature); err != nil {
		return err
	}

	if c.want >= 0 && c.read != c.want {
		return errChunkedLength
	}

	return io.EOF
}

// trailers reads the trailing headers and their signature, which either follows
// them directly or, as AWS documents it, after an empty line.
func (c *chunkReader) trailers() (trailers, signature string, err error) {
	apart := false

	for {
		line, err := c.line()
		if err != nil {
			return "", "", err
		}

		if line == "" {
			if apart || signature != "" || !c.signer.signsTrailers() {
				return trailers, signature, nil
			}

			apart = true

			continue
		}

		name, value, ok := strings.Cut(line, ":")
		name, value = strings.ToLower(strings.TrimSpace(name)), strings.TrimSpace(value)

		switch {
		case !ok:
			return "", "", errChunkedBody
		case name == trailerSignature:
			signature = value
		default:
			trailers += name + ":" + value + "\n"
		}
	}
}

// line reads a line without its end. A line longer than the buffer is an error.
func (c *chunkReader) line() (string, error) {
	line, err := c.src.ReadSlice('\n')
	if err != nil {
		return "", errChunkedBody
	}

	return strings.TrimSuffix(string(line[:len(line)-1]), "\r"), nil
}

// chunkSigner checks the signatures of a body. Each one covers the one before,
// and the first the signature of the request. A nil chunkSigner checks nothing.
type chunkSigner struct {
	key      []byte
	in       *signInputs
	previous string
	trailers bool // the trailing headers are signed too
	data     hash.Hash
}

func (s *chunkSigner) checkChunk(signature string) error {
	if s == nil {
		return nil
	}

	empty := sha256.Sum256(nil)
	sum := hex.EncodeToString(s.data.Sum(nil))
	s.data.Reset()

	return s.check("-PAYLOAD", signature, hex.EncodeToString(empty[:]), sum)
}

func (s *chunkSigner) signsTrailers() bool { return s != nil && s.trailers }

func (s *chunkSigner) checkTrailers(trailers, signature string) error {
	if !s.signsTrailers() {
		return nil
	}

	sum := sha256.Sum256([]byte(trailers))

	return s.check("-TRAILER", signature, hex.EncodeToString(sum[:]))
}

func (s *chunkSigner) check(kind, signature string, hashes ...string) error {
	scope := strings.Join([]string{s.in.dateStamp, s.in.region, s.in.service, terminator}, "/")
	text := strings.Join(slices.Concat([]string{algorithm + kind, s.in.amzDate, scope, s.previous}, hashes), "\n")

	s.previous = hex.EncodeToString(sign(s.key, []byte(text)))
	if !hmac.Equal([]byte(s.previous), []byte(signature)) {
		return errChunkSignature
	}

	return nil
}

// checkChunks checks the chunk signatures of a body that is signed in chunks.
// The signature of the request is right by then and covers the header that says
// so. The chunks of STREAMING-UNSIGNED-PAYLOAD-TRAILER have no signatures.
func checkChunks(r *http.Request, body, key []byte, in *signInputs) error {
	kind := r.Header.Get("X-Amz-Content-Sha256")
	if kind != streamingSigned && kind != streamingTrailer {
		return nil
	}

	chunks := &chunkReader{
		src: bufio.NewReader(bytes.NewReader(body)), want: -1,
		signer: &chunkSigner{key: key, in: in, previous: in.signature, trailers: kind == streamingTrailer, data: sha256.New()},
	}

	if _, err := io.Copy(io.Discard, chunks); err != nil {
		return errBadSignature()
	}

	return nil
}
