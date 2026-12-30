package servetest

import (
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRenderErrorKeepsComparedHeadersOnly(t *testing.T) {
	h := http.Header{}
	h.Set("Content-Type", "application/json")
	h.Set("X-Amzn-Errortype", "NotFound")
	h.Set("X-Amzn-Requestid", "abc")

	got, err := RenderError(404, h, []byte(`{"b":"x","a":"127.0.0.1:4566","requestId":"r1"}`))
	if err != nil {
		t.Fatal(err)
	}

	want := "status: 404\nContent-Type: application/json\nX-Amzn-Errortype: NotFound\n\n" +
		"{\n  \"a\": \"{host}\",\n  \"b\": \"x\",\n  \"requestId\": \"{reqid}\"\n}\n"
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

func TestNormaliseErrorTextAndJSONArrays(t *testing.T) {
	if got := NormaliseErrorText("at localhost:4566 on 2026-01-02T03:04:05Z"); got != "at {host} on {time}" {
		t.Errorf("NormaliseErrorText = %q", got)
	}

	h := http.Header{}
	h.Set("Content-Type", "application/json")

	got, err := RenderError(400, h, []byte(`{"list":["localhost:1",2]}`))
	if err != nil {
		t.Fatal(err)
	}

	if want := "status: 400\nContent-Type: application/json\n\n{\n  \"list\": [\n    \"{host}\",\n    2\n  ]\n}\n"; got != want {
		t.Errorf("RenderError = %q, want %q", got, want)
	}
}

func TestRenderErrorRejectsBadJSON(t *testing.T) {
	h := http.Header{}
	h.Set("Content-Type", "application/json")

	if _, err := RenderError(400, h, []byte(`{"a":`)); err == nil {
		t.Error("RenderError accepted a JSON body that does not parse")
	}
}

func TestRenderErrorCases(t *testing.T) {
	cases := []ErrorCase{
		{Section: ErrorSectionPairs, Name: "text", Write: func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "at Mon, 02 Jan 2006 15:04:05 GMT", http.StatusTeapot)
		}},
		{Section: ErrorSectionCodes, Name: "xml", Write: func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/xml")
			w.Header().Set("X-Amz-Request-Id", "123")
			w.Header().Set("X-Custom", "id 0a1b2c3d-0000-4000-8000-123456789abc")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("<Error><RequestId>r-1</RequestId><At>2026-01-02T03:04:05Z</At></Error>"))
		}},
		{Section: ErrorSectionCodes, Name: "bad json", Write: func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"message":"a "quoted" word"}`))
		}},
		{Section: ErrorSectionCodes, Name: "panics", Write: func(http.ResponseWriter, *http.Request) {
			panic("boom")
		}},
	}

	want := `[codes]
## xml
status: 404
Content-Type: application/xml
X-Amz-Request-Id: {reqid}
X-Custom: id {uuid}

<Error><RequestId>{reqid}</RequestId><At>{time}</At></Error>

## bad json
status: 400
Content-Type: application/json

invalid JSON body:
{"message":"a "quoted" word"}

## panics
panic: boom

[pairs]
## text
status: 418
Content-Type: text/plain; charset=utf-8
X-Content-Type-Options: nosniff

at {time}

`

	if got := RenderErrorCases(cases); got != want {
		t.Errorf("got\n%s\nwant\n%s\ndiff:\n%s", got, want, lineDiff(want, got))
	}
}

func TestRenderErrorCasesCBORAndMultipart(t *testing.T) {
	cbor := func(body string) func(http.ResponseWriter, *http.Request) {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/cbor")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(body))
		}
	}

	outer, inner := multipart.NewWriter(io.Discard).Boundary(), multipart.NewWriter(io.Discard).Boundary()
	cases := []ErrorCase{
		{Section: ErrorSectionCodes, Name: "cbor", Write: cbor("\xa2\x66__type\x61X\x67message\x61m")},
		{Section: ErrorSectionCodes, Name: "cbor reordered", Write: cbor("\xa2\x67message\x61m\x66__type\x61X")},
		{Section: ErrorSectionCodes, Name: "bad cbor", Write: cbor("\x62a")},
		{Section: ErrorSectionCodes, Name: "multipart", Write: func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "multipart/mixed; boundary="+outer)
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte("--" + outer + "\nContent-Type: multipart/mixed; boundary=" + inner + "\n\n--" + inner +
				"\nx\n--" + inner + "--\n--" + outer + "--"))
		}},
	}

	cborWant := "status: 400\nContent-Type: application/cbor\n\n{\n  \"__type\": \"X\",\n  \"message\": \"m\"\n}\n\n"
	want := "[codes]\n## cbor\n" + cborWant + "## cbor reordered\n" + cborWant +
		"## bad cbor\nstatus: 400\nContent-Type: application/cbor\n\ninvalid CBOR body:\n6261\n\n" +
		"## multipart\nstatus: 202\nContent-Type: multipart/mixed; boundary={boundary1}\n\n" +
		"--{boundary1}\nContent-Type: multipart/mixed; boundary={boundary2}\n\n--{boundary2}\nx\n--{boundary2}--\n--{boundary1}--\n\n"

	if got := RenderErrorCases(cases); got != want {
		t.Errorf("got\n%s\nwant\n%s\ndiff:\n%s", got, want, lineDiff(want, got))
	}

	h := http.Header{}
	h.Set("Content-Type", `multipart/mixed; boundary="`+outer+`"`)

	got, err := RenderError(http.StatusAccepted, h, []byte("--"+outer+"--"))
	if err != nil {
		t.Fatal(err)
	}

	if want := "status: 202\nContent-Type: multipart/mixed; boundary=\"{boundary1}\"\n\n--{boundary1}--\n"; got != want {
		t.Errorf("RenderError = %q, want %q", got, want)
	}
}

func TestCheckErrorsGoldenRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "testdata", "errors.golden")
	cases := []ErrorCase{{Section: ErrorSectionReasons, Name: "r", Write: func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusConflict)
	}}}

	CheckErrorsGolden(t, path, true, cases)
	CheckErrorsGolden(t, path, false, cases)

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	if !strings.HasPrefix(string(data), "[reasons]\n## r\nstatus: 409\n") {
		t.Errorf("golden = %q", data)
	}
}

func TestLineDiffNamesChangedLines(t *testing.T) {
	got := lineDiff("a\nb\nc", "a\nx\nc\nd")
	want := "line 2:\n- b\n+ x\nline 4:\n- \n+ d\n"

	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
