package sigv4

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/server/authctx"
)

// The two uploads that Amazon S3 documents with their signatures: 65 KiB of the
// letter a in chunks of 64 KiB, without and with a trailing header.
// https://docs.aws.amazon.com/AmazonS3/latest/API/sigv4-streaming.html
// https://docs.aws.amazon.com/AmazonS3/latest/API/sigv4-streaming-trailers.html
const (
	docSecret = "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"

	plainSeed     = "4f232c4386841ef735655705268965c44a0e4690baa4adea153f7db9fa80a0a9"
	plainChunk1   = "ad80c730a21e5b8d04586a2213dd63b9a0e99e0e2307b0ade35a65485a288648"
	plainChunk2   = "0055627c9e194cb4542bae2aa5492e3c1575bbb81b612b7d234b86a503ef5497"
	plainLast     = "b6c6ea8a5354eaf15b3cb7646744f4275b71ea724fed81ceb9323e279d449df9"
	trailerSeed   = "106e2a8a18243abcf37539882f36619c00e2dfc72633413f02d3b74544bfeb8e"
	trailerChunk1 = "b474d8862b1487a5145d686f57f013e54db672cee1c953b3010fb58501ef5aa2"
	trailerChunk2 = "1c1344b170168f8e65b41376b44b20fe354e373826ccbbe2c1d40a8cae51e5c7"
	trailerLast   = "2ca2aba2005185cf7159c6277faf83795951dd77a3a99e6e65d5c9f85863f992"
	trailerSig    = "d81f82fc3505edab99d459891051a732e8730629a2e4a59689829ca17fe2e435"
)

func docBody(chunk1, chunk2, last, trailers string) string {
	return "10000;chunk-signature=" + chunk1 + "\r\n" + strings.Repeat("a", 65536) + "\r\n" +
		"400;chunk-signature=" + chunk2 + "\r\n" + strings.Repeat("a", 1024) + "\r\n" +
		"0;chunk-signature=" + last + "\r\n" + trailers + "\r\n"
}

func docRequest(kind, signed, signature, body string) *http.Request {
	r := httptest.NewRequest(http.MethodPut, "https://s3.amazonaws.com/examplebucket/chunkObject.txt", strings.NewReader(body))
	r.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential=AKIAIOSFODNN7EXAMPLE/20130524/us-east-1/s3/aws4_request,"+
		"SignedHeaders="+signed+",Signature="+signature)
	r.Header.Set("X-Amz-Date", "20130524T000000Z")
	r.Header.Set("X-Amz-Storage-Class", "REDUCED_REDUNDANCY")
	r.Header.Set("X-Amz-Content-Sha256", kind)
	r.Header.Set("X-Amz-Decoded-Content-Length", "66560")
	r.Header.Set("Content-Encoding", "aws-chunked")

	return r
}

func plainRequest(body string) *http.Request {
	r := docRequest(streamingSigned,
		"content-encoding;content-length;host;x-amz-content-sha256;x-amz-date;x-amz-decoded-content-length;x-amz-storage-class", plainSeed, body)
	r.ContentLength = 66824

	return r
}

func trailerRequest(body string) *http.Request {
	r := docRequest(streamingTrailer,
		"content-encoding;host;x-amz-content-sha256;x-amz-date;x-amz-decoded-content-length;x-amz-storage-class;x-amz-trailer", trailerSeed, body)
	r.Header.Set("X-Amz-Trailer", "x-amz-checksum-crc32c")

	return r
}

func TestVerifyChunks(t *testing.T) {
	plain := docBody(plainChunk1, plainChunk2, plainLast, "")
	trailer := docBody(trailerChunk1, trailerChunk2, trailerLast,
		"x-amz-checksum-crc32c:sOO8/Q==\r\nx-amz-trailer-signature:"+trailerSig+"\r\n")
	apart := docBody(trailerChunk1, trailerChunk2, trailerLast,
		"x-amz-checksum-crc32c:sOO8/Q==\n\r\nx-amz-trailer-signature:"+trailerSig+"\r\n")

	for _, tc := range []struct {
		name string
		req  func(string) *http.Request
		body string
		ok   bool
	}{
		{"plain", plainRequest, plain, true},
		{"trailer", trailerRequest, trailer, true},
		{"trailer and signature apart", trailerRequest, apart, true},
		{"wrong signature apart", trailerRequest, strings.Replace(apart, trailerSig, trailerLast, 1), false},
		{"changed trailer apart", trailerRequest, strings.Replace(apart, "sOO8", "sOO9", 1), false},
		{"no signature apart", trailerRequest, docBody(trailerChunk1, trailerChunk2, trailerLast, "x-amz-checksum-crc32c:sOO8/Q==\n\r\n"), false},
		{"changed data", plainRequest, strings.Replace(plain, "aaaa", "aaab", 1), false},
		{"changed last chunk", plainRequest, strings.Replace(plain, "a\r\n0;", "b\r\n0;", 1), false},
		{"missing chunk", plainRequest, "0;chunk-signature=" + plainLast + "\r\n\r\n", false},
		{"cut before the last chunk", plainRequest, plain[:strings.Index(plain, "0;chunk-signature="+plainLast)], false},
		{"no signatures", plainRequest, "10400\r\n" + strings.Repeat("a", 66560) + "\r\n0\r\n\r\n", false},
		{"other body", plainRequest, "hello", false},
		{"empty body", plainRequest, "", false},
		{"changed trailer", trailerRequest, strings.Replace(trailer, "sOO8", "sOO9", 1), false},
		{"unsigned trailer", trailerRequest, docBody(trailerChunk1, trailerChunk2, trailerLast, "x-amz-checksum-crc32c:sOO8/Q==\r\n"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clock := config.NewFakeClock(time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC))
			lookup := func(string) (string, authctx.Principal, bool) { return docSecret, authctx.Principal{}, true }

			if _, err := Verify(tc.req(tc.body), []byte(tc.body), lookup, clock); (err == nil) != tc.ok {
				t.Errorf("Verify: %v, want ok %v", err, tc.ok)
			}
		})
	}
}

func TestDecodeChunked(t *testing.T) {
	const framed = "5\r\nhello\r\n6;chunk-signature=x\r\n world\r\n0\r\nx-amz-checksum-crc32:DUoRhQ==\r\n\r\n"

	for _, tc := range []struct {
		name, encoding, sha, length, body string
		want, wantEncoding                string
		fails                             bool
	}{
		{name: "plain body", body: framed, want: framed},
		{name: "other encoding", encoding: "gzip", sha: "UNSIGNED-PAYLOAD", body: framed, want: framed, wantEncoding: "gzip"},
		{name: "by encoding", encoding: "aws-chunked", length: "11", body: framed, want: "hello world"},
		{name: "by hash", sha: "STREAMING-UNSIGNED-PAYLOAD-TRAILER", length: "11", body: framed, want: "hello world"},
		{name: "two encodings", encoding: "AWS-Chunked, gzip", body: framed, want: "hello world", wantEncoding: "gzip"},
		{name: "empty object", encoding: "aws-chunked", length: "0", body: "0\r\n\r\n"},
		{name: "too long", encoding: "aws-chunked", length: "10", body: framed, fails: true},
		{name: "too short", encoding: "aws-chunked", length: "12", body: framed, fails: true},
		{name: "bad length", encoding: "aws-chunked", length: "-1", body: framed, fails: true},
		{name: "not chunked", encoding: "aws-chunked", body: "hello world", fails: true},
		{name: "negative size", encoding: "aws-chunked", body: "-5\r\nhello\r\n0\r\n\r\n", fails: true},
		{name: "wrong size", encoding: "aws-chunked", body: "4\r\nhello\r\n0\r\n\r\n", fails: true},
		{name: "cut in a chunk", encoding: "aws-chunked", body: framed[:7], fails: true},
		{name: "cut in the trailers", encoding: "aws-chunked", body: framed[:len(framed)-4], fails: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPut, "/b/k", strings.NewReader(tc.body))
			for name, v := range map[string]string{
				"Content-Encoding": tc.encoding, "X-Amz-Content-Sha256": tc.sha, "X-Amz-Decoded-Content-Length": tc.length,
			} {
				if v != "" {
					r.Header.Set(name, v)
				}
			}

			out := DecodeChunked(r)

			got, err := io.ReadAll(out.Body)
			if tc.fails {
				if err == nil {
					t.Fatalf("read %q, want an error", got)
				}

				return
			}

			if err != nil || !bytes.Equal(got, []byte(tc.want)) {
				t.Errorf("body %q, %v, want %q", got, err, tc.want)
			}

			if enc := out.Header.Get("Content-Encoding"); enc != tc.wantEncoding {
				t.Errorf("Content-Encoding %q, want %q", enc, tc.wantEncoding)
			}
		})
	}
}
