package cloudfunctions_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpprov "github.com/stackshy/cloudemu/v2/providers/gcp"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// recordingEngine is a config.FunctionEngine that records deployments so the
// upload-staging wire path can be tested without a real runtime.
type recordingEngine struct {
	mu       sync.Mutex
	deployed map[string][]byte
	frames   map[string]string
}

func newRecordingEngine() *recordingEngine {
	return &recordingEngine{deployed: map[string][]byte{}, frames: map[string]string{}}
}

//nolint:gocritic // fn is the by-value DTO defined by the FunctionEngine contract
func (e *recordingEngine) Deploy(_ context.Context, fn config.FunctionDeployment) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	e.deployed[fn.Name] = fn.Code
	e.frames[fn.Name] = fn.Framework

	return nil
}

func (e *recordingEngine) Invoke(_ context.Context, name string, _ []byte) (config.FunctionResult, error) {
	// Echo the currently-deployed package so a test can observe which code
	// version is live after an update.
	e.mu.Lock()
	defer e.mu.Unlock()

	return config.FunctionResult{Payload: e.deployed[name]}, nil
}

func (e *recordingEngine) Remove(_ context.Context, _ string) error { return nil }

const functionsPath = "/v1/projects/p1/locations/us-central1/functions"

// functionName is the resource name of a function under functionsPath, the name
// an engine deploys it by.
func functionName(id string) string { return strings.TrimPrefix(functionsPath, "/v1/") + "/" + id }

func newUploadServer(t *testing.T) (*httptest.Server, *recordingEngine) {
	t.Helper()

	ts, eng, _ := newUploadCloud(t)

	return ts, eng
}

// newUploadCloud is newUploadServer with the provider behind it.
func newUploadCloud(t *testing.T) (*httptest.Server, *recordingEngine, *gcpprov.Provider) {
	t.Helper()

	eng := newRecordingEngine()
	cloud := cloudemu.NewGCP(config.WithGCPProjects("p1"), config.WithFunctionEngine(eng))
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{CloudFunctions: cloud.CloudFunctions}))
	t.Cleanup(ts.Close)

	return ts, eng, cloud
}

func genUploadURL(t *testing.T, ts *httptest.Server) string {
	t.Helper()

	resp, err := http.Post(ts.URL+functionsPath+":generateUploadUrl", "application/json", nil)
	if err != nil {
		t.Fatalf("generateUploadUrl: %v", err)
	}
	defer resp.Body.Close()

	var out struct {
		UploadURL string `json:"uploadUrl"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if out.UploadURL == "" {
		t.Fatal("empty uploadUrl")
	}

	return out.UploadURL
}

func put(t *testing.T, url string, body []byte) int {
	t.Helper()

	req, err := http.NewRequest(http.MethodPut, url, bytes.NewReader(body))
	if err != nil {
		t.Fatalf("new PUT: %v", err)
	}

	req.Header.Set("Content-Type", "application/zip")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("PUT: %v", err)
	}
	defer resp.Body.Close()

	return resp.StatusCode
}

func createFn(t *testing.T, ts *httptest.Server, name, entryPoint, uploadURL string) int {
	t.Helper()

	body, _ := json.Marshal(map[string]any{
		"entryPoint":      entryPoint,
		"runtime":         "python312",
		"httpsTrigger":    map[string]any{},
		"sourceUploadUrl": uploadURL,
	})

	resp, err := http.Post(ts.URL+functionsPath+"?functionId="+name, "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(resp.Body)
		t.Logf("create %s = %d %s", name, resp.StatusCode, msg)
	}

	return resp.StatusCode
}

func TestUploadStagingHappyPath(t *testing.T) {
	ts, eng := newUploadServer(t)

	uploadURL := genUploadURL(t, ts)
	if code := put(t, uploadURL, []byte("zip-bytes")); code != http.StatusOK {
		t.Fatalf("PUT status = %d", code)
	}

	if code := createFn(t, ts, "fn1", "hello", uploadURL); code != http.StatusOK {
		t.Fatalf("create status = %d", code)
	}

	if got := string(eng.deployed[functionName("fn1")]); got != "zip-bytes" {
		t.Fatalf("deployed code = %q", got)
	}

	if eng.frames[functionName("fn1")] != "http" {
		t.Fatalf("framework = %q, want http", eng.frames[functionName("fn1")])
	}
}

func TestUploadUnknownTokenRejected(t *testing.T) {
	ts, _ := newUploadServer(t)

	// A PUT to a token this server never minted is a 404.
	bogus := ts.URL + functionsPath + ":uploadSource?token=deadbeef"
	if code := put(t, bogus, []byte("x")); code != http.StatusNotFound {
		t.Fatalf("PUT unknown token = %d, want 404", code)
	}

	// A create referencing a token with no staged bytes is a 400, not a silent
	// stub-backed function.
	if code := createFn(t, ts, "fn1", "hello", bogus); code != http.StatusBadRequest {
		t.Fatalf("create unknown token = %d, want 400", code)
	}
}

func TestUploadDoubleConsumeRejected(t *testing.T) {
	ts, _ := newUploadServer(t)

	uploadURL := genUploadURL(t, ts)
	if code := put(t, uploadURL, []byte("zip-bytes")); code != http.StatusOK {
		t.Fatalf("PUT status = %d", code)
	}

	if code := createFn(t, ts, "fn1", "hello", uploadURL); code != http.StatusOK {
		t.Fatalf("first create = %d", code)
	}

	// The token was consumed by the first create; a second create with the same
	// URL must fail rather than reuse stale bytes.
	if code := createFn(t, ts, "fn2", "hello", uploadURL); code != http.StatusBadRequest {
		t.Fatalf("second create = %d, want 400", code)
	}
}

func TestUploadMissingEntryPointRejected(t *testing.T) {
	ts, _ := newUploadServer(t)

	uploadURL := genUploadURL(t, ts)
	if code := put(t, uploadURL, []byte("zip-bytes")); code != http.StatusOK {
		t.Fatalf("PUT status = %d", code)
	}

	if code := createFn(t, ts, "fn1", "", uploadURL); code != http.StatusBadRequest {
		t.Fatalf("create without entryPoint = %d, want 400", code)
	}
}

// TestEntryPointDefaultsToFunctionID checks that a deploy without an entryPoint
// runs the function named after its id, in both APIs and also after a patch that
// clears the field.
func TestEntryPointDefaultsToFunctionID(t *testing.T) {
	ts, _ := newUploadServer(t)

	code, reply := send(t, http.MethodPost, ts.URL+functionsPath+"?functionId=uploaded",
		`{"runtime":"python312","httpsTrigger":{},"sourceRepository":{"url":"`+gen1Source().Url+`"}}`)
	if code != http.StatusOK {
		t.Fatalf("v1 create without entryPoint = %d %s", code, reply)
	}

	code, reply = send(t, http.MethodPost, ts.URL+v2Functions+"?functionId=second",
		`{"buildConfig":{"runtime":"nodejs22","source":{"repoSource":{"repoName":"r"}}}}`)
	if code != http.StatusOK {
		t.Fatalf("v2 create without entryPoint = %d %s", code, reply)
	}

	first, err := v1Client(t, ts.URL).Projects.Locations.Functions.Get(functionName("uploaded")).Do()
	if err != nil || first.EntryPoint != "uploaded" {
		t.Fatalf("v1 get = %+v, %v, want entryPoint uploaded", first, err)
	}

	wantEntryPoint := func(want string) {
		t.Helper()

		var got struct{ BuildConfig struct{ EntryPoint string } }
		getJSON(t, ts.URL+v2Functions+"/second", &got)

		if got.BuildConfig.EntryPoint != want {
			t.Errorf("v2 entryPoint = %q, want %q", got.BuildConfig.EntryPoint, want)
		}
	}

	wantEntryPoint("second")

	for _, tc := range []struct{ body, want string }{
		{`{"buildConfig":{"entryPoint":"other"}}`, "other"}, {`{}`, "second"},
	} {
		if code, reply := send(t, http.MethodPatch, ts.URL+v2Functions+"/second?updateMask=buildConfig.entryPoint",
			tc.body); code != http.StatusOK {
			t.Fatalf("patch %s = %d %s", tc.body, code, reply)
		}

		wantEntryPoint(tc.want)
	}
}

// TestReadsStripUploadURLSignature checks that Get and List return the
// sourceUploadUrl without its signature, while create still validates it.
func TestReadsStripUploadURLSignature(t *testing.T) {
	ts, _ := newUploadServer(t)

	uploadURL := genUploadURL(t, ts)
	if code := put(t, uploadURL, []byte("zip-bytes")); code != http.StatusOK {
		t.Fatalf("PUT status = %d", code)
	}

	if code := createFn(t, ts, "signed", "hello", uploadURL); code != http.StatusOK {
		t.Fatalf("create status = %d", code)
	}

	want, _, _ := strings.Cut(uploadURL, "?")

	var got struct {
		SourceUploadURL string `json:"sourceUploadUrl"`
	}

	getJSON(t, ts.URL+functionsPath+"/signed", &got)

	if got.SourceUploadURL != want {
		t.Errorf("get sourceUploadUrl = %q, want %q", got.SourceUploadURL, want)
	}

	var list struct {
		Functions []struct {
			SourceUploadURL string `json:"sourceUploadUrl"`
		} `json:"functions"`
	}

	getJSON(t, ts.URL+functionsPath, &list)

	if len(list.Functions) != 1 || list.Functions[0].SourceUploadURL != want {
		t.Errorf("list = %+v, want one function with sourceUploadUrl %q", list.Functions, want)
	}
}

func getJSON(t *testing.T, url string, out any) {
	t.Helper()

	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s = %d, want 200", url, resp.StatusCode)
	}

	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		t.Fatalf("decode %s: %v", url, err)
	}
}

// TestGen2UploadIsStoredInReportedBucket checks that an upload lands at the
// storageSource generateUploadUrl reported, and that a deploy from it runs it.
func TestGen2UploadIsStoredInReportedBucket(t *testing.T) {
	ts, eng, cloud := newArchiveServer(t)
	ctx := context.Background()

	for _, content := range []string{"first", "second"} {
		code, reply := send(t, http.MethodPost, ts.URL+v2Functions+":generateUploadUrl", "{}")
		if code != http.StatusOK {
			t.Fatalf("generateUploadUrl = %d %s", code, reply)
		}

		var up struct {
			UploadURL     string `json:"uploadUrl"`
			StorageSource struct {
				Bucket string `json:"bucket"`
				Object string `json:"object"`
			} `json:"storageSource"`
		}
		if err := json.Unmarshal([]byte(reply), &up); err != nil {
			t.Fatalf("decode: %v", err)
		}

		other := strings.Replace(up.UploadURL, "/projects/demo/", "/projects/other/", 1)
		if code := put(t, other, []byte(content)); code != http.StatusNotFound {
			t.Fatalf("PUT to a different project = %d, want 404", code)
		}

		if code := put(t, up.UploadURL, []byte(content)); code != http.StatusOK {
			t.Fatalf("PUT = %d", code)
		}

		src := up.StorageSource

		obj, err := cloud.GCS.GetObject(ctx, src.Bucket, src.Object)
		if err != nil || string(obj.Data) != content || obj.Info.ContentType != "application/zip" {
			t.Fatalf("uploaded object = %+v, %v, want %q", obj, err, content)
		}

		// The project in the upload path owns the bucket.
		if owner, err := cloud.GCS.BucketProject(ctx, src.Bucket); err != nil || owner != "demo" {
			t.Errorf("bucket project = %q, %v", owner, err)
		}

		body := `{"buildConfig":{"runtime":"python312","entryPoint":"h","source":{"storageSource":{"bucket":"` +
			src.Bucket + `","object":"` + src.Object + `"}}}}`
		if code, reply := send(t, http.MethodPost, ts.URL+v2Functions+"?functionId=up-"+content, body); code != http.StatusOK {
			t.Fatalf("create = %d %s", code, reply)
		}

		if got := string(eng.deployed[runParent+"/functions/up-"+content]); got != content {
			t.Errorf("deployed = %q, want %q", got, content)
		}
	}

	unknown := ts.URL + v2Functions + ":uploadSource?token=deadbeef"
	if code := put(t, unknown, []byte("x")); code != http.StatusNotFound {
		t.Errorf("PUT with an unknown token = %d, want 404", code)
	}
}
