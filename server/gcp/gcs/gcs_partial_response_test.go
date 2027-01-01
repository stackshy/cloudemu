package gcs_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestGCSBucketInsertRequiresProject(t *testing.T) {
	g := newRawGCS(t)

	status, _, body := g.do(http.MethodPost, "/storage/v1/b", `{"name":"no-project-bucket"}`)
	if status != http.StatusBadRequest || !strings.Contains(body, "Required parameter: project") ||
		!strings.Contains(body, `"reason":"required"`) {
		t.Fatalf("insert without project: %d %s", status, body)
	}

	if status, _, _ = g.do(http.MethodGet, "/storage/v1/b/no-project-bucket", ""); status != http.StatusNotFound {
		t.Errorf("bucket must not exist after a rejected insert: %d", status)
	}
}

func TestGCSEmptyListsOmitItems(t *testing.T) {
	g := newRawGCS(t)

	_, _, body := g.do(http.MethodGet, "/storage/v1/b?project=nobody", "")
	if strings.Contains(body, "items") {
		t.Errorf("empty buckets.list must omit items: %s", body)
	}

	g.createBucket("empty-list")

	_, _, body = g.do(http.MethodGet, "/storage/v1/b/empty-list/o", "")
	if strings.Contains(body, "items") || !strings.Contains(body, "storage#objects") {
		t.Errorf("empty objects.list must omit items: %s", body)
	}
}

func TestGCSFieldsPartialResponse(t *testing.T) {
	g := newRawGCS(t)
	g.createBucket("fields-bucket")
	g.upload("fields-bucket", "one.txt", "1")
	g.upload("fields-bucket", "two.txt", "22")

	decode := func(body string) map[string]any {
		var m map[string]any
		if err := json.Unmarshal([]byte(body), &m); err != nil {
			t.Fatalf("decode %q: %v", body, err)
		}

		return m
	}

	_, _, body := g.do(http.MethodGet, "/storage/v1/b/fields-bucket?fields=name,iamConfiguration/publicAccessPrevention", "")
	m := decode(body)

	if len(m) != 2 || m["name"] != "fields-bucket" || m["iamConfiguration"].(map[string]any)["publicAccessPrevention"] == nil {
		t.Errorf("bucket fields = %s", body)
	}

	_, _, body = g.do(http.MethodGet, "/storage/v1/b/fields-bucket/o?fields=items(name,size)", "")
	items := decode(body)["items"].([]any)

	if len(items) != 2 {
		t.Fatalf("items = %s", body)
	}

	first := items[0].(map[string]any)
	if len(first) != 2 || first["name"] != "one.txt" || first["size"] != "1" {
		t.Errorf("item = %v", first)
	}

	if _, _, body = g.do(http.MethodGet, "/storage/v1/b/fields-bucket/o/two.txt?fields=generation", ""); len(decode(body)) != 1 {
		t.Errorf("object fields = %s", body)
	}

	if _, _, body = g.do(http.MethodGet, "/storage/v1/b?project=p&fields=items/name", ""); !strings.Contains(body, `{"items":[{"name":"fields-bucket"}]}`) {
		t.Errorf("buckets.list fields = %s", body)
	}

	status, _, body := g.do(http.MethodGet, "/storage/v1/b/fields-bucket?fields=name,(", "")
	if status != http.StatusBadRequest || !strings.Contains(body, "Invalid field selection") {
		t.Errorf("malformed fields: %d %s", status, body)
	}
}

func TestGCSPutReplacesAndPatchMerges(t *testing.T) {
	g := newRawGCS(t)
	g.createBucket("put-bucket")
	g.upload("put-bucket", "o", "data")

	obj := "/storage/v1/b/put-bucket/o/o"

	g.do(http.MethodPatch, obj, `{"cacheControl":"no-cache","metadata":{"a":"1","b":"2"}}`)

	_, _, body := g.do(http.MethodPatch, obj, `{"metadata":{"c":"3"}}`)
	if !strings.Contains(body, `"a":"1"`) || !strings.Contains(body, `"c":"3"`) || !strings.Contains(body, "no-cache") {
		t.Errorf("PATCH must merge: %s", body)
	}

	_, _, body = g.do(http.MethodPut, obj, `{"metadata":{"c":"3"}}`)
	if strings.Contains(body, `"a":"1"`) || strings.Contains(body, "no-cache") || !strings.Contains(body, `"c":"3"`) {
		t.Errorf("PUT must replace: %s", body)
	}

	bucket := "/storage/v1/b/put-bucket"

	g.do(http.MethodPatch, bucket, `{"labels":{"x":"1"},"versioning":{"enabled":true}}`)
	g.do(http.MethodPatch, bucket, `{"labels":{"y":"2"}}`)

	_, _, body = g.do(http.MethodGet, bucket, "")
	if !strings.Contains(body, `"x":"1"`) || !strings.Contains(body, `"y":"2"`) || !strings.Contains(body, `"enabled":true`) {
		t.Errorf("bucket PATCH must merge: %s", body)
	}

	_, _, body = g.do(http.MethodPut, bucket, `{"labels":{"z":"3"}}`)
	if strings.Contains(body, `"x":"1"`) || strings.Contains(body, `"enabled":true`) || !strings.Contains(body, `"z":"3"`) {
		t.Errorf("bucket PUT must replace: %s", body)
	}
}

func TestGCSDefaultBucketIAMPolicyBindings(t *testing.T) {
	g := newRawGCS(t)
	g.createBucket("iam-default")

	_, _, body := g.do(http.MethodGet, "/storage/v1/b/iam-default/iam", "")
	for _, want := range []string{
		`"role":"roles/storage.legacyBucketOwner","members":["projectEditor:p","projectOwner:p"]`,
		`"role":"roles/storage.legacyBucketReader","members":["projectViewer:p"]`,
		`"role":"roles/storage.legacyObjectOwner"`,
		`"role":"roles/storage.legacyObjectReader"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("default policy missing %s: %s", want, body)
		}
	}
}
