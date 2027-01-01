package cloudfunctions_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// TestDeployNeedsOneSource checks that a deploy without a source, with two of
// them or from an object that does not exist fails and leaves no function.
func TestDeployNeedsOneSource(t *testing.T) {
	ts, _, cloud := newArchiveServer(t)

	if err := cloud.GCS.CreateBucket(context.Background(), "src"); err != nil {
		t.Fatalf("CreateBucket: %v", err)
	}

	generation := putSource(t, cloud, "zip")

	const (
		v1Fields = `"runtime":"nodejs22","entryPoint":"h","httpsTrigger":{}`
		v1None   = "function: a source is required to deploy a function, " +
			"set one of sourceArchiveUrl, sourceRepository, sourceUploadUrl."
		v2None = "function.build_config.source: a source is required to deploy a function, " +
			"set one of storageSource, repoSource, gitUri."
	)

	v2Body := func(build string) string {
		return `{"buildConfig":{"runtime":"nodejs22","entryPoint":"h"` + build + `}}`
	}

	for _, tc := range []struct {
		name, url, body string
		code            int
		want            string
	}{
		{"v1 none", v1Functions, "{" + v1Fields + "}", http.StatusBadRequest, v1None},
		{"v1 empty repository", v1Functions, "{" + v1Fields + `,"sourceRepository":{}}`, http.StatusBadRequest, v1None},
		{"v1 two", v1Functions, "{" + v1Fields + `,"sourceArchiveUrl":"gs://src/fn.zip","sourceRepository":{"url":"https://x/r"}}`,
			http.StatusBadRequest, "Invalid value at 'function' (oneof), oneof field 'source_code' is already set. Cannot set 'sourceRepository'"},
		{"v1 missing object", v1Functions, "{" + v1Fields + `,"sourceArchiveUrl":"gs://src/none.zip"}`, http.StatusNotFound, "none.zip"},
		{"v2 none", v2Functions, v2Body(""), http.StatusBadRequest, v2None},
		{"v2 empty", v2Functions, v2Body(`,"source":{}`), http.StatusBadRequest, v2None},
		{"v2 two", v2Functions, v2Body(`,"source":{"storageSource":{"bucket":"src","object":"fn.zip"},"repoSource":{"repoName":"r"}}`),
			http.StatusBadRequest,
			"Invalid value at 'function.build_config.source' (oneof), oneof field 'source' is already set. Cannot set 'repoSource'"},
		{"v2 missing bucket", v2Functions, v2Body(`,"source":{"storageSource":{"bucket":"no-such-bucket","object":"none.zip"}}`),
			http.StatusNotFound, "no-such-bucket"},
		{"v2 missing object", v2Functions, v2Body(`,"source":{"storageSource":{"bucket":"src","object":"none.zip"}}`),
			http.StatusNotFound, "none.zip"},
		{"v2 missing generation", v2Functions,
			v2Body(`,"source":{"storageSource":{"bucket":"src","object":"fn.zip","generation":"999999"}}`), http.StatusNotFound, "fn.zip"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, reply := send(t, http.MethodPost, ts.URL+tc.url+"?functionId=refused", tc.body)
			if code != tc.code || !strings.Contains(reply, tc.want) {
				t.Errorf("create = %d %s, want %d %s", code, reply, tc.code, tc.want)
			}

			if code, reply = send(t, http.MethodGet, ts.URL+tc.url+"/refused", ""); code != http.StatusNotFound {
				t.Errorf("get after the refused create = %d %s, want 404", code, reply)
			}
		})
	}

	for id, source := range map[string]string{
		"object":     `{"storageSource":{"bucket":"src","object":"fn.zip"}}`,
		"generation": `{"storageSource":{"bucket":"src","object":"fn.zip","generation":"` + generation + `"}}`,
		"repo":       `{"repoSource":{"projectId":"p","repoName":"r","branchName":"m"}}`,
	} {
		if code, reply := send(t, http.MethodPost, ts.URL+v2Functions+"?functionId="+id, v2Body(`,"source":`+source)); code != http.StatusOK {
			t.Errorf("v2 create from %s = %d %s", id, code, reply)
		}
	}

	if code, reply := send(t, http.MethodPost, ts.URL+v1Functions+"?functionId=v1fn",
		"{"+v1Fields+`,"sourceArchiveUrl":"gs://src/fn.zip"}`); code != http.StatusOK {
		t.Errorf("v1 create = %d %s", code, reply)
	}

	// A v1 patch has the same oneof.
	code, reply := send(t, http.MethodPatch, ts.URL+v1Functions+"/v1fn?updateMask=description",
		`{"sourceArchiveUrl":"gs://src/fn.zip","sourceUploadUrl":"https://x/u"}`)
	wantRefusal(t, code, reply, "Invalid value at 'function' (oneof), oneof field 'source_code' is already set. Cannot set 'sourceUploadUrl'")
}

// TestUploadForGoogleProjectID checks that the v2 upload of a project whose id
// cannot name a bucket keeps the bytes and deploys them.
func TestUploadForGoogleProjectID(t *testing.T) {
	eng := newRecordingEngine()
	cloud := cloudemu.NewGCP(config.WithGCPProjects("google-demo"), config.WithFunctionEngine(eng))
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{CloudFunctions: cloud.CloudFunctions}))
	t.Cleanup(ts.Close)

	const parent = "projects/google-demo/locations/us-central1"

	code, reply := send(t, http.MethodPost, ts.URL+"/v2/"+parent+"/functions:generateUploadUrl", "{}")
	if code != http.StatusOK {
		t.Fatalf("generateUploadUrl = %d %s", code, reply)
	}

	var up struct {
		UploadURL     string          `json:"uploadUrl"`
		StorageSource json.RawMessage `json:"storageSource"`
	}
	if err := json.Unmarshal([]byte(reply), &up); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if code := put(t, up.UploadURL, []byte("zip")); code != http.StatusOK {
		t.Fatalf("PUT = %d", code)
	}

	code, reply = send(t, http.MethodPost, ts.URL+"/v2/"+parent+"/functions?functionId=fn",
		`{"buildConfig":{"runtime":"nodejs22","entryPoint":"h","source":{"storageSource":`+string(up.StorageSource)+`}}}`)
	if code != http.StatusOK {
		t.Fatalf("create = %d %s", code, reply)
	}

	if got := string(eng.deployed[parent+"/functions/fn"]); got != "zip" {
		t.Errorf("deployed %q, want the uploaded bytes", got)
	}
}

// TestGen1CreateAndPatchRefusals checks the v1 answers for a mask that would
// leave no source and for a patch of a missing function, and that the
// buildpackStack of gcloud alpha is accepted and not stored.
func TestGen1CreateAndPatchRefusals(t *testing.T) {
	ts, _ := newUploadServer(t)

	code, reply := send(t, http.MethodPost, ts.URL+functionsPath+"?functionId=fn",
		`{"runtime":"nodejs22","entryPoint":"h","httpsTrigger":{},"buildpackStack":"google-22",`+
			`"sourceRepository":{"url":"`+gen1Source().Url+`"}}`)
	if code != http.StatusOK {
		t.Fatalf("create with buildpackStack = %d %s", code, reply)
	}

	code, before := send(t, http.MethodGet, ts.URL+functionsPath+"/fn", "")
	if code != http.StatusOK || strings.Contains(before, "buildpackStack") {
		t.Fatalf("get = %d %s, want no buildpackStack", code, before)
	}

	code, reply = send(t, http.MethodPatch, ts.URL+functionsPath+"/fn?updateMask=sourceRepository", "{}")
	if code != http.StatusBadRequest {
		t.Errorf("patch that drops the only source = %d %s, want 400", code, reply)
	}

	if _, after := send(t, http.MethodGet, ts.URL+functionsPath+"/fn", ""); after != before {
		t.Errorf("a refused patch changed the function: %s", after)
	}

	code, reply = send(t, http.MethodPatch, ts.URL+functionsPath+"/none?updateMask=runtime", `{"runtime":"cobol99"}`)
	if code != http.StatusNotFound {
		t.Errorf("patch of a missing function = %d %s, want 404", code, reply)
	}
}
