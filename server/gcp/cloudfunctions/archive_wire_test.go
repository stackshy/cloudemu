package cloudfunctions_test

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	cloudfunctions "google.golang.org/api/cloudfunctions/v1"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpprovider "github.com/stackshy/cloudemu/v2/providers/gcp"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	sdrv "github.com/stackshy/cloudemu/v2/services/serverless/driver"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// newArchiveServer wires a Cloud Functions server whose create() can resolve a
// gs:// sourceArchiveUrl from the in-process GCS backend.
func newArchiveServer(t *testing.T) (*httptest.Server, *recordingEngine, *gcpprovider.Provider) {
	t.Helper()

	eng := newRecordingEngine()
	cloud := cloudemu.NewGCP(config.WithGCPProjects("demo", "p1"), config.WithFunctionEngine(eng))
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{
		CloudFunctions: cloud.CloudFunctions,
		Storage:        cloud.GCS,
	}))
	t.Cleanup(ts.Close)

	return ts, eng, cloud
}

func createFromArchive(t *testing.T, ts *httptest.Server, name, entryPoint, archiveURL string) int {
	t.Helper()

	body, _ := json.Marshal(map[string]any{
		"entryPoint":       entryPoint,
		"runtime":          "python312",
		"httpsTrigger":     map[string]any{},
		"sourceArchiveUrl": archiveURL,
	})

	resp, err := http.Post(ts.URL+functionsPath+"?functionId="+name, "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	defer resp.Body.Close()

	return resp.StatusCode
}

func TestSourceArchiveURLRunsRealCode(t *testing.T) {
	ts, eng, cloud := newArchiveServer(t)
	ctx := context.Background()

	archive := []byte("archive-zip-bytes")
	if err := cloud.GCS.CreateBucket(ctx, "src"); err != nil {
		t.Fatalf("CreateBucket: %v", err)
	}

	if err := cloud.GCS.PutObject(ctx, "src", "fn.zip", archive, "application/zip", nil); err != nil {
		t.Fatalf("PutObject: %v", err)
	}

	if code := createFromArchive(t, ts, "arcfn", "hello", "gs://src/fn.zip"); code != http.StatusOK {
		t.Fatalf("create status = %d, want 200", code)
	}

	// The GCS object bytes must reach the engine (real code), under the http
	// framework contract gen1 uses, not a silent echo stub.
	if got := string(eng.deployed[functionName("arcfn")]); got != string(archive) {
		t.Fatalf("archive bytes did not reach the engine: got %q", got)
	}

	if eng.frames[functionName("arcfn")] != "http" {
		t.Fatalf("framework = %q, want http", eng.frames[functionName("arcfn")])
	}
}

func TestSourceArchiveURLMissingObjectFails(t *testing.T) {
	ts, _, cloud := newArchiveServer(t)

	if err := cloud.GCS.CreateBucket(context.Background(), "src"); err != nil {
		t.Fatalf("CreateBucket: %v", err)
	}

	// The bucket exists but the object does not: fail loudly, not a stub.
	if code := createFromArchive(t, ts, "arcfn", "hello", "gs://src/missing.zip"); code != http.StatusNotFound {
		t.Fatalf("create with missing archive = %d, want 404", code)
	}
}

func TestSourceArchiveURLMalformedRejected(t *testing.T) {
	ts, _, _ := newArchiveServer(t)

	if code := createFromArchive(t, ts, "arcfn", "hello", "https://example.com/fn.zip"); code != http.StatusBadRequest {
		t.Fatalf("create with non-gs archive = %d, want 400", code)
	}
}

// download calls generateDownloadUrl on a v2 function and GETs the URL.
func download(t *testing.T, ts *httptest.Server, name string) (status int, body string) {
	t.Helper()

	code, reply := send(t, http.MethodPost, ts.URL+v2Functions+"/"+name+":generateDownloadUrl", "{}")
	if code != http.StatusOK {
		t.Fatalf("generateDownloadUrl = %d %s", code, reply)
	}

	var out struct {
		DownloadURL string `json:"downloadUrl"`
	}
	if err := json.Unmarshal([]byte(reply), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}

	return send(t, http.MethodGet, out.DownloadURL, "")
}

// TestGenerateDownloadURLServesSource checks that the downloadUrl returns the
// source archive, from an upload, a bucket or a 1st gen deploy.
func TestGenerateDownloadURLServesSource(t *testing.T) {
	ts, _, cloud := newArchiveServer(t)
	ctx := context.Background()

	if err := cloud.GCS.CreateBucket(ctx, "src"); err != nil {
		t.Fatalf("CreateBucket: %v", err)
	}

	if err := cloud.GCS.PutObject(ctx, "src", "fn.zip", []byte("bucket-zip"), "application/zip", nil); err != nil {
		t.Fatalf("PutObject: %v", err)
	}

	_, reply := send(t, http.MethodPost, ts.URL+v2Functions+":generateUploadUrl", "{}")

	var upload struct {
		UploadURL     string          `json:"uploadUrl"`
		StorageSource json.RawMessage `json:"storageSource"`
	}
	if err := json.Unmarshal([]byte(reply), &upload); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if code := put(t, upload.UploadURL, []byte("upload-zip")); code != http.StatusOK {
		t.Fatalf("PUT = %d", code)
	}

	for name, source := range map[string]string{
		"uploaded": `{"storageSource":` + string(upload.StorageSource) + `}`,
		"bucket":   `{"storageSource":{"bucket":"src","object":"fn.zip"}}`,
		"repo":     `{"repoSource":{"repoName":"r","branchName":"m"}}`,
	} {
		if code, body := send(t, http.MethodPost, ts.URL+v2Functions+"?functionId="+name,
			`{"buildConfig":{"runtime":"nodejs22","entryPoint":"h","source":`+source+`}}`); code != http.StatusOK {
			t.Fatalf("create %s = %d %s", name, code, body)
		}
	}

	if code := createFromArchive(t, ts, "gen1", "h", "gs://src/fn.zip"); code != http.StatusOK {
		t.Fatalf("create gen1 = %d", code)
	}

	for name, want := range map[string]string{"uploaded": "upload-zip", "bucket": "bucket-zip"} {
		if code, body := download(t, ts, name); code != http.StatusOK || body != want {
			t.Errorf("download %s = %d %q, want 200 %q", name, code, body, want)
		}
	}

	if code, body := download(t, ts, "repo"); code != http.StatusNotFound {
		t.Errorf("download repo = %d %q, want 404", code, body)
	}

	if code, _ := send(t, http.MethodPost, ts.URL+v2Functions+"/nope:generateDownloadUrl", "{}"); code != http.StatusNotFound {
		t.Errorf("generateDownloadUrl of a missing function = %d, want 404", code)
	}

	// createFromArchive deploys to the project of functionsPath.
	code, body := send(t, http.MethodGet, ts.URL+functionsPath+"/gen1:downloadSource", "")
	if code != http.StatusOK || body != "bucket-zip" {
		t.Errorf("download gen1 = %d %q, want 200 bucket-zip", code, body)
	}
}

// putSource writes data to src/fn.zip and returns the generation of the object.
func putSource(t *testing.T, cloud *gcpprovider.Provider, data string) string {
	t.Helper()

	info, err := cloud.GCS.PutObjectGCS(context.Background(), "src", "fn.zip", []byte(data), "application/zip",
		nil, nil, storagedriver.GCSPrecondition{})
	if err != nil {
		t.Fatalf("PutObjectGCS: %v", err)
	}

	return strconv.FormatInt(info.Generation, 10)
}

func wantDownload(t *testing.T, ts *httptest.Server, name string, wantCode int, want string) {
	t.Helper()

	if code, body := download(t, ts, name); code != wantCode || (code == http.StatusOK && body != want) {
		t.Errorf("download %s = %d %q, want %d %q", name, code, body, wantCode, want)
	}
}

// newVersionedSource is newArchiveServer with a versioned bucket src that holds
// fn.zip twice: "v1" and then "v2". It returns the generation of "v1".
func newVersionedSource(t *testing.T) (*httptest.Server, *recordingEngine, *gcpprovider.Provider, string) {
	t.Helper()

	ts, eng, cloud := newArchiveServer(t)
	ctx := context.Background()

	if err := cloud.GCS.CreateBucket(ctx, "src"); err != nil {
		t.Fatalf("CreateBucket: %v", err)
	}

	if err := cloud.GCS.SetBucketVersioning(ctx, "src", true); err != nil {
		t.Fatalf("SetBucketVersioning: %v", err)
	}

	first := putSource(t, cloud, "v1")
	putSource(t, cloud, "v2")

	return ts, eng, cloud, first
}

// TestDownloadURLServesDeployedSource checks that the downloadUrl of a function
// deployed from a bucket returns the archive read at the deploy: of the pinned
// generation when there is one, whatever happens to the object later.
func TestDownloadURLServesDeployedSource(t *testing.T) {
	ts, eng, cloud, first := newVersionedSource(t)

	for name, source := range map[string]string{
		"latest": `{"bucket":"src","object":"fn.zip"}`,
		"pinned": `{"bucket":"src","object":"fn.zip","generation":"` + first + `"}`,
	} {
		if code, body := send(t, http.MethodPost, ts.URL+v2Functions+"?functionId="+name,
			`{"buildConfig":{"runtime":"nodejs22","entryPoint":"h","source":{"storageSource":`+source+`}}}`); code != http.StatusOK {
			t.Fatalf("create %s = %d %s", name, code, body)
		}
	}

	putSource(t, cloud, "v3")

	wantDownload(t, ts, "latest", http.StatusOK, "v2")
	wantDownload(t, ts, "pinned", http.StatusOK, "v1")

	if err := cloud.GCS.DeleteObject(context.Background(), "src", "fn.zip"); err != nil {
		t.Fatalf("DeleteObject: %v", err)
	}

	wantDownload(t, ts, "latest", http.StatusOK, "v2")

	if got := string(eng.deployed[runParent+"/functions/pinned"]); got != "v1" {
		t.Errorf("engine runs %q, want the archive of the pinned generation", got)
	}
}

// TestPatchedSourceDownload checks which archive a function has after a patch:
// only a patch that names the source reads it again, and a new source without an
// archive leaves none. A patch to no source or to one that does not exist is
// refused and changes nothing.
func TestPatchedSourceDownload(t *testing.T) {
	const (
		bucketSource  = `{"storageSource":{"bucket":"src","object":"fn.zip"}}`
		missingSource = `{"storageSource":{"bucket":"src","object":"none.zip"}}`
		repoSource    = `{"repoSource":{"repoName":"r","branchName":"m"}}`
	)

	build := func(source string) string { return `{"buildConfig":{"runtime":"nodejs22","source":` + source + `}}` }

	for _, tc := range []struct {
		name, mask, body string
		deleted          bool
		patchCode        int // 0 for 200
		wantCode         int
		want             string
	}{
		{name: "description", mask: "description", body: `{"description":"d"}`, wantCode: http.StatusOK, want: "v2"},
		{name: "runtime with a source outside the mask", mask: "buildConfig.runtime", body: build(bucketSource),
			wantCode: http.StatusOK, want: "v2"},
		{name: "no mask, no source", body: `{"description":"d"}`, wantCode: http.StatusOK, want: "v2"},
		{name: "no mask", body: build(bucketSource), wantCode: http.StatusOK, want: "v3"},
		{name: "source", mask: "buildConfig.source", body: build(bucketSource), wantCode: http.StatusOK, want: "v3"},
		{name: "parent", mask: "build_config", body: build(bucketSource), wantCode: http.StatusOK, want: "v3"},
		{name: "same source, object gone", mask: "buildConfig", body: build(bucketSource), deleted: true,
			wantCode: http.StatusOK, want: "v2"},
		{name: "missing object", mask: "buildConfig.source.storageSource.object", body: build(missingSource),
			patchCode: http.StatusNotFound, wantCode: http.StatusOK, want: "v2"},
		{name: "repository", mask: "buildConfig.source", body: build(repoSource), wantCode: http.StatusNotFound},
		{name: "cleared", mask: "buildConfig.source", body: `{}`,
			patchCode: http.StatusBadRequest, wantCode: http.StatusOK, want: "v2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ts, _, cloud, first := newVersionedSource(t)

			if code, body := send(t, http.MethodPost, ts.URL+v2Functions+"?functionId=fn", build(bucketSource)); code != http.StatusOK {
				t.Fatalf("create = %d %s", code, body)
			}

			putSource(t, cloud, "v3")

			if tc.deleted {
				if err := cloud.GCS.DeleteObject(context.Background(), "src", "fn.zip"); err != nil {
					t.Fatalf("DeleteObject: %v", err)
				}
			}

			url := ts.URL + v2Functions + "/fn"
			_, before := send(t, http.MethodGet, url, "")

			code, body := send(t, http.MethodPatch, url+"?updateMask="+tc.mask, tc.body)
			if code != cmp.Or(tc.patchCode, http.StatusOK) {
				t.Fatalf("patch = %d %s", code, body)
			}

			if _, after := send(t, http.MethodGet, url, ""); tc.patchCode != 0 && after != before {
				t.Errorf("a refused patch changed the function: %s", after)
			}

			wantDownload(t, ts, "fn", tc.wantCode, tc.want)

			// A later patch can pin an older generation.
			pin := `{"storageSource":{"bucket":"src","object":"fn.zip","generation":"` + first + `"}}`
			if code, body := send(t, http.MethodPatch, url+"?updateMask=buildConfig.source", build(pin)); code != http.StatusOK {
				t.Fatalf("patch to the first generation = %d %s", code, body)
			}

			wantDownload(t, ts, "fn", http.StatusOK, "v1")
		})
	}
}

// TestSDKGen1GenerateDownloadURL checks the v1 method, which serves 1st gen
// functions only and whose versionId names the current version or none.
func TestSDKGen1GenerateDownloadURL(t *testing.T) {
	ts, _, cloud := newArchiveServer(t)
	ctx := context.Background()

	if err := cloud.GCS.CreateBucket(ctx, "src"); err != nil {
		t.Fatalf("CreateBucket: %v", err)
	}

	putSource(t, cloud, "gen1-zip")

	if code := createFromArchive(t, ts, "gen1", "h", "gs://src/fn.zip"); code != http.StatusOK {
		t.Fatalf("create gen1 = %d", code)
	}

	parent := strings.TrimPrefix(functionsPath, "/v1/")

	if code, reply := send(t, http.MethodPost, ts.URL+"/v2/"+parent+"?functionId=gen2",
		`{"buildConfig":{"runtime":"nodejs22","entryPoint":"h","source":{"storageSource":{"bucket":"src","object":"fn.zip"}}}}`); code !=
		http.StatusOK {
		t.Fatalf("create gen2 = %d %s", code, reply)
	}

	fns := v1Client(t, ts.URL).Projects.Locations.Functions

	for _, version := range []uint64{0, 1} {
		out, err := fns.GenerateDownloadUrl(functionName("gen1"), &cloudfunctions.GenerateDownloadUrlRequest{VersionId: version}).Do()
		if err != nil {
			t.Fatalf("GenerateDownloadUrl version %d: %v", version, err)
		}

		if code, body := send(t, http.MethodGet, out.DownloadUrl, ""); code != http.StatusOK || body != "gen1-zip" {
			t.Errorf("GET downloadUrl = %d %q, want 200 gen1-zip", code, body)
		}
	}

	// A proto client leaves the body out when it sets no field.
	if code, reply := send(t, http.MethodPost, ts.URL+functionsPath+"/gen1:generateDownloadUrl", ""); code != http.StatusOK {
		t.Errorf("without a body = %d %s", code, reply)
	}

	for id, version := range map[string]uint64{"gen1": 7, "gen2": 0, "missing": 0} {
		_, err := fns.GenerateDownloadUrl(functionName(id), &cloudfunctions.GenerateDownloadUrlRequest{VersionId: version}).Do()
		wantAPIError(t, err, http.StatusNotFound)
	}
}

// TestDownloadURLKeepsItsVersion: a URL made for a version does not serve the
// source of a later one.
func TestDownloadURLKeepsItsVersion(t *testing.T) {
	ts, _, cloud := newArchiveServer(t)

	if err := cloud.GCS.CreateBucket(context.Background(), "src"); err != nil {
		t.Fatalf("CreateBucket: %v", err)
	}

	putSource(t, cloud, "first")

	if code := createFromArchive(t, ts, "gen1", "h", "gs://src/fn.zip"); code != http.StatusOK {
		t.Fatalf("create = %d", code)
	}

	out, err := v1Client(t, ts.URL).Projects.Locations.Functions.GenerateDownloadUrl(
		functionName("gen1"), &cloudfunctions.GenerateDownloadUrlRequest{VersionId: 1}).Do()
	if err != nil {
		t.Fatalf("GenerateDownloadUrl: %v", err)
	}

	putSource(t, cloud, "second")

	if code, body := send(t, http.MethodPatch, ts.URL+functionsPath+"/gen1?updateMask=sourceArchiveUrl",
		`{"sourceArchiveUrl":"gs://src/fn.zip"}`); code != http.StatusOK {
		t.Fatalf("patch = %d %s", code, body)
	}

	if code, body := send(t, http.MethodGet, out.DownloadUrl, ""); code != http.StatusNotFound {
		t.Errorf("old URL = %d %q, want 404", code, body)
	}
}

// TestDownloadURLKeepsItsSource: a direct Go update changes the source without
// a new version, and a URL saved before it does not serve the new one.
func TestDownloadURLKeepsItsSource(t *testing.T) {
	ts, _, cloud := newArchiveServer(t)
	ctx := context.Background()

	if err := cloud.GCS.CreateBucket(ctx, "src"); err != nil {
		t.Fatalf("CreateBucket: %v", err)
	}

	putSource(t, cloud, "first")

	if code := createFromArchive(t, ts, "gen1", "h", "gs://src/fn.zip"); code != http.StatusOK {
		t.Fatalf("create = %d", code)
	}

	out, err := v1Client(t, ts.URL).Projects.Locations.Functions.GenerateDownloadUrl(
		functionName("gen1"), &cloudfunctions.GenerateDownloadUrlRequest{VersionId: 1}).Do()
	if err != nil {
		t.Fatalf("GenerateDownloadUrl: %v", err)
	}

	if code, body := send(t, http.MethodGet, out.DownloadUrl, ""); code != http.StatusOK || body != "first" {
		t.Fatalf("new URL = %d %q, want 200 first", code, body)
	}

	if _, err := cloud.CloudFunctions.UpdateFunction(ctx, "projects/p1/locations/us-central1/functions/gen1",
		sdrv.FunctionConfig{Code: []byte("second")}); err != nil {
		t.Fatalf("UpdateFunction: %v", err)
	}

	if code, body := send(t, http.MethodGet, out.DownloadUrl, ""); code != http.StatusNotFound {
		t.Errorf("saved URL = %d %q, want 404", code, body)
	}
}

// holdingWriter tries to hold the function while the response body is written.
type holdingWriter struct {
	*httptest.ResponseRecorder
	hold func() bool
	free bool
}

func (w *holdingWriter) Write(b []byte) (int, error) {
	w.free = w.hold()

	return w.ResponseRecorder.Write(b)
}

// TestDownloadDoesNotHoldTheFunctionWhileWriting: a slow download does not keep
// a patch of the function waiting.
func TestDownloadDoesNotHoldTheFunctionWhileWriting(t *testing.T) {
	ts, _, cloud := newArchiveServer(t)
	if err := cloud.GCS.CreateBucket(context.Background(), "src"); err != nil {
		t.Fatalf("CreateBucket: %v", err)
	}

	putSource(t, cloud, "zip")

	if code := createFromArchive(t, ts, "gen1", "hello", "gs://src/fn.zip"); code != http.StatusOK {
		t.Fatalf("create = %d", code)
	}

	w := &holdingWriter{ResponseRecorder: httptest.NewRecorder(), hold: func() bool {
		held := make(chan struct{})

		go func() {
			_, release := cloud.CloudFunctions.HoldGen1Function(context.Background(), "projects/p1/locations/us-central1/functions/gen1")
			release()
			close(held)
		}()

		select {
		case <-held:
			return true
		case <-time.After(time.Second):
			return false
		}
	}}

	ts.Config.Handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, functionsPath+"/gen1:downloadSource", nil))

	if w.Code != http.StatusOK || w.Body.String() != "zip" || !w.free {
		t.Errorf("download = %d %q, function free while writing = %v", w.Code, w.Body.String(), w.free)
	}
}
