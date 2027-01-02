package gcp_test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/intercept"
	"github.com/stackshy/cloudemu/v2/features/ratelimit"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	logdriver "github.com/stackshy/cloudemu/v2/services/logging/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

func newBatchTestServer(t *testing.T) *httptest.Server {
	t.Helper()

	d := gcpserver.DriversFrom(cloudemu.NewGCP(config.WithGCPProjects("cloudemu", "demo")))
	ts := httptest.NewServer(gcpserver.New(d))
	t.Cleanup(ts.Close)

	return ts
}

func makeBatchRequest(t *testing.T, ts *httptest.Server, body []byte, boundary string) *http.Response {
	t.Helper()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, ts.URL+"/batch/compute/v1", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}

	req.Header.Set("Content-Type", "multipart/mixed; boundary="+boundary)

	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}

	return resp
}

type batchRespPart struct {
	contentID string
	resp      *http.Response
	body      []byte
}

func readBatchResponse(t *testing.T, resp *http.Response) []batchRespPart {
	t.Helper()

	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("POST /batch/compute/v1: status=%d body=%s", resp.StatusCode, raw)
	}

	mediaType, params, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || mediaType != "multipart/mixed" || params["boundary"] == "" {
		t.Fatalf("Content-Type=%q err=%v, want multipart/mixed with boundary", resp.Header.Get("Content-Type"), err)
	}

	mr := multipart.NewReader(resp.Body, params["boundary"])

	var parts []batchRespPart

	for {
		p, err := mr.NextPart()
		if err == io.EOF {
			break
		}

		if err != nil {
			t.Fatalf("NextPart: %v", err)
		}

		raw, err := io.ReadAll(p)
		if err != nil {
			t.Fatalf("ReadAll part: %v", err)
		}

		innerResp, err := http.ReadResponse(bufio.NewReader(bytes.NewReader(raw)), nil)
		if err != nil {
			t.Fatalf("ReadResponse from part %q: %v", raw, err)
		}

		innerBody, err := io.ReadAll(innerResp.Body)
		_ = innerResp.Body.Close()
		if err != nil {
			t.Fatalf("ReadAll inner body: %v", err)
		}

		parts = append(parts, batchRespPart{
			contentID: p.Header.Get("Content-ID"),
			resp:      innerResp,
			body:      innerBody,
		})
	}

	return parts
}

func TestComputeBatchMixedRequests(t *testing.T) {
	ts := newBatchTestServer(t)

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)

	addPart := func(contentID, rawReq string) {
		h := make(textproto.MIMEHeader)
		h.Set("Content-Type", "application/http")
		if contentID != "" {
			h.Set("Content-ID", contentID)
		}

		pw, err := mw.CreatePart(h)
		if err != nil {
			t.Fatal(err)
		}

		if _, err := pw.Write([]byte(rawReq)); err != nil {
			t.Fatal(err)
		}
	}

	diskBody := `{"name":"batch-disk","sizeGb":"10"}`
	addPart("<create-1>",
		"POST /compute/v1/projects/cloudemu/zones/us-central1-a/disks HTTP/1.1\r\n"+
			"Content-Type: application/json\r\n\r\n"+diskBody)
	addPart("<list-1>",
		"GET /compute/v1/projects/cloudemu/zones/us-central1-a/instanceGroupManagers HTTP/1.1\r\n"+
			"Accept: application/json\r\n\r\n")
	addPart("bare-id",
		"GET /compute/v1/projects/cloudemu/zones/us-central1-a/disks/batch-disk HTTP/1.1\r\n\r\n")
	addPart("<nested>",
		"POST /batch/compute/v1 HTTP/1.1\r\n"+
			"Content-Type: multipart/mixed; boundary=b\r\n\r\n--b--")

	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}

	resp := makeBatchRequest(t, ts, buf.Bytes(), mw.Boundary())
	parts := readBatchResponse(t, resp)

	if len(parts) != 4 {
		t.Fatalf("got %d parts, want 4", len(parts))
	}

	if parts[0].contentID != "<response-create-1>" || parts[0].resp.StatusCode != http.StatusOK {
		t.Errorf("part 0: id=%q status=%d body=%s", parts[0].contentID, parts[0].resp.StatusCode, parts[0].body)
	}

	if parts[1].contentID != "<response-list-1>" || parts[1].resp.StatusCode != http.StatusOK {
		t.Errorf("part 1: id=%q status=%d body=%s", parts[1].contentID, parts[1].resp.StatusCode, parts[1].body)
	}

	var migList map[string]any
	if err := json.Unmarshal(parts[1].body, &migList); err != nil || migList["kind"] != "compute#instanceGroupManagerList" {
		t.Errorf("part 1 body=%s err=%v, want compute#instanceGroupManagerList", parts[1].body, err)
	}

	if parts[2].contentID != "response-bare-id" || parts[2].resp.StatusCode != http.StatusOK {
		t.Errorf("part 2: id=%q status=%d body=%s", parts[2].contentID, parts[2].resp.StatusCode, parts[2].body)
	}

	if parts[3].contentID != "<response-nested>" || parts[3].resp.StatusCode != http.StatusBadRequest {
		t.Errorf("part 3 (nested batch): id=%q status=%d body=%s, want 400",
			parts[3].contentID, parts[3].resp.StatusCode, parts[3].body)
	}
}

// TestComputeBatchClientForms covers the forms clients send a call in: gcloud
// ends header lines with a bare newline and sets a Content-Length, and a call
// without a body may leave out the blank line after its headers.
func TestComputeBatchClientForms(t *testing.T) {
	ts := newBatchTestServer(t)

	const zone = "/compute/v1/projects/cloudemu/zones/us-central1-a"

	body := "--===1==\n" +
		"Content-Type: application/http\nMIME-Version: 1.0\nContent-Transfer-Encoding: binary\nContent-ID: <u-u+0>\n\n" +
		"POST " + zone + "/disks?alt=json HTTP/1.1\nContent-Type: application/json\nMIME-Version: 1.0\n" +
		"content-length: 27\nHost: 127.0.0.1\n\n" + `{"name":"d1","sizeGb":"10"}` + "\n" +
		"--===1==\nContent-Type: application/http\nContent-ID: <u-u+1>\n\n" +
		"GET " + zone + "/disks/d1\n" +
		"--===1==\nContent-Type: application/http\nContent-ID: <u-u+2>\n\n" +
		"GET " + zone + "/disks/d1 HTTP/1.1\n" +
		"--===1==\nContent-Type: application/http\nContent-ID: <u-u+3>\n\n" +
		"GET " + zone + "/disks/none HTTP/1.1\n\n" +
		"--===1==\nContent-Type: application/http\nContent-ID: <u-u+4>\n\n" +
		"GET /v1/projects/cloudemu/topics HTTP/1.1\n\n" +
		"--===1==--"

	parts := readBatchResponse(t, makeBatchRequest(t, ts, []byte(body), `"===1=="`))

	// The second call has no HTTP version, the last one is of another API.
	want := []int{http.StatusOK, http.StatusOK, http.StatusOK, http.StatusNotFound, http.StatusBadRequest}
	if len(parts) != len(want) {
		t.Fatalf("got %d parts, want %d", len(parts), len(want))
	}

	for i, p := range parts {
		if id := fmt.Sprintf("<response-u-u+%d>", i); p.contentID != id || p.resp.StatusCode != want[i] {
			t.Errorf("part %d: id=%q status=%d, want %q %d: %s", i, p.contentID, p.resp.StatusCode, id, want[i], p.body)
		}
	}
}

// TestComputeBatchCallWithoutVersion covers calls whose request line has no
// HTTP version, the form Google's batch guide writes its examples in.
func TestComputeBatchCallWithoutVersion(t *testing.T) {
	ts := newBatchTestServer(t)

	const disks = "/compute/v1/projects/cloudemu/zones/us-central1-a/disks"

	for _, tc := range []struct {
		name, call string
		want       int
		wantBody   string
	}{
		{"headers and body", "POST " + disks + "\r\nContent-Type: application/json\r\n\r\n" + `{"name":"d1"}`, http.StatusOK, "insert"},
		{"content length", "POST " + disks + "\nContent-Length: 13\n\n" + `{"name":"d2"}`, http.StatusOK, "insert"},
		{"body only", "POST " + disks + "\r\n\r\n" + `{"name":"d3"}`, http.StatusOK, "insert"},
		{"headers only", "GET " + disks + "/d1\r\nAccept: application/json\r\n\r\n", http.StatusOK, `"d1"`},
		{"headers without a blank line", "GET " + disks + "/d2\nAccept: application/json", http.StatusOK, `"d2"`},
		{"request line only", "GET " + disks + "/d3", http.StatusOK, `"d3"`},
		{"trailing space", "GET " + disks + "/d3 \r\n\r\n", http.StatusOK, `"d3"`},
		{"no path", "GET\r\n\r\n", http.StatusBadRequest, "malformed HTTP request"},
		{"bad version", "GET " + disks + " HTTP/x\r\n\r\n", http.StatusBadRequest, "malformed HTTP version"},
	} {
		body := "--b\r\nContent-Type: application/http\r\n\r\n" + tc.call + "\r\n--b--"

		parts := readBatchResponse(t, makeBatchRequest(t, ts, []byte(body), "b"))
		if len(parts) != 1 {
			t.Fatalf("%s: got %d parts, want 1", tc.name, len(parts))
		}

		if got := parts[0]; got.resp.StatusCode != tc.want || !strings.Contains(string(got.body), tc.wantBody) {
			t.Errorf("%s: status=%d body=%s, want %d with %q", tc.name, got.resp.StatusCode, got.body, tc.want, tc.wantBody)
		}
	}
}

// TestComputeBatchAuditsEachCall checks that a batched write gets its own audit
// entry and the batch request around it gets none.
func TestComputeBatchAuditsEachCall(t *testing.T) {
	p := cloudemu.NewGCP(config.WithGCPProjects("cloudemu", "demo"))
	ts := httptest.NewServer(gcpserver.New(gcpserver.DriversFrom(p)))
	t.Cleanup(ts.Close)

	body := "--b\r\nContent-Type: application/http\r\n\r\n" +
		"POST /compute/v1/projects/demo/zones/us-central1-a/disks HTTP/1.1\r\n\r\n" + `{"name":"d1"}` + "\r\n--b--"
	parts := readBatchResponse(t, makeBatchRequest(t, ts, []byte(body), "b"))

	if len(parts) != 1 || parts[0].resp.StatusCode != http.StatusOK || parts[0].contentID != "" {
		t.Fatalf("batched insert: %+v", parts)
	}

	events, err := p.CloudLogging.GetLogEvents(scope.WithProject(t.Context(), "demo"),
		&logdriver.LogQueryInput{LogGroup: auditLogName})
	if err != nil || len(events) != 1 || !strings.Contains(events[0].Message, "disks") {
		t.Fatalf("project audit log = %+v, %v, want the one insert", events, err)
	}

	// The batch request itself names no project, so it would land in the default one.
	events, err = p.CloudLogging.GetLogEvents(t.Context(), &logdriver.LogQueryInput{LogGroup: auditLogName})
	if err == nil && len(events) != 0 {
		t.Fatalf("the batch request itself was audited: %+v", events)
	}
}

// TestComputeBatchAuth checks that the credentials of the batch request apply
// to its calls.
func TestComputeBatchAuth(t *testing.T) {
	d := gcpserver.DriversFrom(cloudemu.NewGCP(config.WithGCPProjects("cloudemu", "demo")))
	d.EnforceAuth, d.AdminToken = true, "batch-admin"
	ts := httptest.NewServer(gcpserver.New(d))
	t.Cleanup(ts.Close)

	const call = "--b\r\nContent-Type: application/http\r\n\r\nGET /compute/v1/projects/demo/zones HTTP/1.1\r\n"

	body := call + "\r\n" + call + "Authorization: Bearer wrong\r\n\r\n--b--"

	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, ts.URL+"/batch/compute/v1", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}

	req.Header.Set("Content-Type", "multipart/mixed; boundary=b")
	req.Header.Set("Authorization", "Bearer batch-admin")

	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}

	parts := readBatchResponse(t, resp)
	if len(parts) != 2 || parts[0].resp.StatusCode != http.StatusOK || parts[1].resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("parts = %+v, want 200 with the batch credentials and 401 with the call's own", parts)
	}
}

func TestComputeBatchErrors(t *testing.T) {
	ts := newBatchTestServer(t)

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, ts.URL+"/batch/compute/v1", nil)
	if err != nil {
		t.Fatal(err)
	}

	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()

	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("GET /batch/compute/v1: status=%d, want 405", resp.StatusCode)
	}

	badReq, err := http.NewRequestWithContext(t.Context(), http.MethodPost, ts.URL+"/batch/compute/v1", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}

	badReq.Header.Set("Content-Type", "application/json")

	badResp, err := ts.Client().Do(badReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = badResp.Body.Close()

	if badResp.StatusCode != http.StatusBadRequest {
		t.Errorf("non-multipart POST /batch/compute/v1: status=%d, want 400", badResp.StatusCode)
	}

	call := "--b\r\nContent-Type: application/http\r\n\r\nGET /compute/v1/projects/demo/zones/us-central1-a HTTP/1.1\r\n\r\n"
	for name, tc := range map[string]struct{ body, want string }{
		"empty":          {"--b--", "0 items"},
		"no end":         {call, "EOF"},
		"too many calls": {strings.Repeat(call, 1001) + "--b--", "more than 1000 calls"},
	} {
		resp := makeBatchRequest(t, ts, []byte(tc.body), "b")
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()

		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(raw), tc.want) {
			t.Errorf("%s: status=%d body=%s, want 400 with %q", name, resp.StatusCode, raw, tc.want)
		}
	}
}

func TestComputeBatchWithMarkedContext(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	limit := ratelimit.New(0, 1, clock)
	cloud := cloudemu.NewGCP(config.WithClock(clock), config.WithGCPProjects("demo"), config.WithInterceptors(limit))
	srv := gcpserver.New(gcpserver.DriversFrom(cloud))

	const call = "--b\r\nContent-Type: application/http\r\n\r\nGET /compute/v1/projects/demo/zones/us-central1-a/disks HTTP/1.1\r\n\r\n"

	ctx := intercept.WithRequest(t.Context())
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/batch/compute/v1", strings.NewReader(call+call+"--b--"))
	req.Header.Set("Content-Type", "multipart/mixed; boundary=b")

	w := httptest.NewRecorder()
	srv.ServeHTTP(w, req)

	parts := readBatchResponse(t, w.Result())
	if len(parts) != 2 {
		t.Fatalf("parts = %d, want 2", len(parts))
	}

	if parts[0].resp.StatusCode != http.StatusOK || parts[1].resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("statuses = %d, %d, want 200, 429", parts[0].resp.StatusCode, parts[1].resp.StatusCode)
	}
}

// TestComputeBatchCallsAreRequests: the query parameters of the batch apply to
// each call, and each call counts against a request limit.
func TestComputeBatchCallsAreRequests(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	limit := ratelimit.New(0, 4, clock)
	cloud := cloudemu.NewGCP(config.WithClock(clock), config.WithGCPProjects("demo"), config.WithInterceptors(limit))
	ts := httptest.NewServer(gcpserver.New(gcpserver.DriversFrom(cloud)))
	t.Cleanup(ts.Close)

	for _, name := range []string{"a", "b"} {
		resp, err := ts.Client().Post(ts.URL+"/compute/v1/projects/demo/zones/us-central1-a/disks", "application/json",
			strings.NewReader(`{"name":"`+name+`"}`))
		if err != nil {
			t.Fatal(err)
		}

		_ = resp.Body.Close()
	}

	const call = "--b\r\nContent-Type: application/http\r\n\r\nGET /compute/v1/projects/demo/zones/us-central1-a/disks HTTP/1.1\r\n\r\n"

	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, ts.URL+"/batch/compute/v1?maxResults=1",
		strings.NewReader(call+call+call+"--b--"))
	if err != nil {
		t.Fatal(err)
	}

	req.Header.Set("Content-Type", "multipart/mixed; boundary=b")

	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}

	parts := readBatchResponse(t, resp)
	if len(parts) != 3 {
		t.Fatalf("parts = %d, want 3", len(parts))
	}

	var list struct {
		Items []json.RawMessage `json:"items"`
	}

	if err := json.Unmarshal(parts[0].body, &list); err != nil || len(list.Items) != 1 {
		t.Errorf("first call: items = %d, err %v, want the 1 that maxResults of the batch allows", len(list.Items), err)
	}

	// Two inserts leave two tokens for the three calls.
	got := []int{parts[0].resp.StatusCode, parts[1].resp.StatusCode, parts[2].resp.StatusCode}
	if got[0] != http.StatusOK || got[2] != http.StatusTooManyRequests {
		t.Errorf("statuses = %v, want the calls to run out of tokens", got)
	}
}
