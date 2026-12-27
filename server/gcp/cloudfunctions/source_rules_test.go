package cloudfunctions_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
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
