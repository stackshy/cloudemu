package gcs_test

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"cloud.google.com/go/iam"
	"cloud.google.com/go/storage"
)

func TestSDKBucketMetagenerationPreconditions(t *testing.T) {
	ctx := context.Background()
	c, _ := newParityClient(t)
	b := parityBucket(t, c, "meta-bkt", nil)

	_, err := b.If(storage.BucketConditions{MetagenerationMatch: 9}).Attrs(ctx)
	wantAPIError(t, err, http.StatusPreconditionFailed, "conditionNotMet")

	err = b.If(storage.BucketConditions{MetagenerationMatch: 9}).Delete(ctx)
	wantAPIError(t, err, http.StatusPreconditionFailed, "conditionNotMet")

	if err := b.If(storage.BucketConditions{MetagenerationMatch: 1}).Delete(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestSDKBucketSettingsRoundTrip(t *testing.T) {
	ctx := context.Background()
	c, _ := newParityClient(t)
	b := parityBucket(t, c, "set-bkt", nil)

	attrs, err := b.Update(ctx, storage.BucketAttrsToUpdate{
		Website: &storage.BucketWebsite{MainPageSuffix: "index.html"}, DefaultEventBasedHold: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	if attrs.Website == nil || attrs.Website.MainPageSuffix != "index.html" || !attrs.DefaultEventBasedHold {
		t.Fatalf("attrs = %+v", attrs)
	}

	held := write(t, b.Object("k"), "v")
	if !held.EventBasedHold {
		t.Fatal("new object must get the default event-based hold")
	}

	wantAPIError(t, b.Object("k").Delete(ctx), http.StatusForbidden, "objectUnderActiveHold")

	attrs, err = b.Update(ctx, storage.BucketAttrsToUpdate{Website: &storage.BucketWebsite{}, DefaultEventBasedHold: false})
	if err != nil {
		t.Fatal(err)
	}

	if attrs.Website != nil || attrs.DefaultEventBasedHold || attrs.Created.IsZero() {
		t.Fatalf("after update = %+v", attrs)
	}
}

func TestSDKPublicAccessPrevention(t *testing.T) {
	ctx := context.Background()
	c, _ := newParityClient(t)
	b := parityBucket(t, c, "pap-bkt", &storage.BucketAttrs{PublicAccessPrevention: storage.PublicAccessPreventionEnforced})
	write(t, b.Object("k"), "v")

	policy, err := b.IAM().Policy(ctx)
	if err != nil {
		t.Fatal(err)
	}

	policy.Add(iam.AllUsers, "roles/storage.objectViewer")
	wantAPIError(t, b.IAM().SetPolicy(ctx, policy), http.StatusPreconditionFailed, "conditionNotMet")

	wantAPIError(t, b.Object("k").ACL().Set(ctx, storage.AllUsers, storage.RoleReader),
		http.StatusPreconditionFailed, "conditionNotMet")
}

func rawStatus(t *testing.T, method, url, body string, header map[string]string) (int, string, http.Header) {
	t.Helper()

	req, err := http.NewRequestWithContext(context.Background(), method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}

	for k, v := range header {
		req.Header.Set(k, v)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}

	defer resp.Body.Close()

	data, _ := io.ReadAll(resp.Body)

	return resp.StatusCode, string(data), resp.Header
}

func TestRawParityRoutes(t *testing.T) {
	ctx := context.Background()
	c, url := newParityClient(t)
	b := parityBucket(t, c, "raw-bkt", nil)
	write(t, b.Object("a.txt"), "hello")

	if _, err := b.Update(ctx, storage.BucketAttrsToUpdate{CORS: []storage.CORS{
		{Origins: []string{"http://x"}, Methods: []string{"GET"}, ResponseHeaders: []string{"Content-Type"}},
	}}); err != nil {
		t.Fatal(err)
	}

	code, body, _ := rawStatus(t, http.MethodGet, url+"/download/storage/v1/b/raw-bkt/o/a.txt?alt=media", "", nil)
	if code != http.StatusOK || body != "hello" {
		t.Errorf("download route = %d %q", code, body)
	}

	// Well-formed names the resource does not have are just absent; only an
	// unparsable selector is rejected.
	for fields, want := range map[string]int{
		"owner":                 http.StatusOK,
		"satisfiesPZS,ipFilter": http.StatusOK,
		"hierarchicalNamespace": http.StatusOK,
		"customPlacementConfig": http.StatusOK,
		"name,nope":             http.StatusOK,
		"items(":                http.StatusBadRequest,
	} {
		if code, body, _ := rawStatus(t, http.MethodGet, url+"/storage/v1/b/raw-bkt?fields="+fields, "", nil); code != want {
			t.Errorf("bucket fields=%s: %d %s", fields, code, body)
		}
	}

	// The selector gcloud storage rsync sends.
	rsync := "items/name,items/size,items/kmsKeyName,items/customerEncryption,items/metadata,items/crc32c,nextPageToken"
	code, body, _ = rawStatus(t, http.MethodGet, url+"/storage/v1/b/raw-bkt/o?fields="+rsync, "", nil)
	if code != http.StatusOK || !strings.Contains(body, `"name":"a.txt"`) {
		t.Errorf("rsync selector = %d %s", code, body)
	}

	q := &storage.Query{}
	if err := q.SetAttrSelection([]string{"Name", "Owner", "CustomTime", "KMSKeyName", "Contexts"}); err != nil {
		t.Fatal(err)
	}

	if a, err := b.Objects(ctx, q).Next(); err != nil || a.Name != "a.txt" {
		t.Errorf("SetAttrSelection list = %+v %v", a, err)
	}

	code, body, _ = rawStatus(t, http.MethodGet, url+"/storage/v1/b/raw-bkt/managedFolders", "", nil)
	if code != http.StatusOK || !strings.Contains(body, "storage#managedFolders") {
		t.Errorf("managedFolders = %d %s", code, body)
	}

	// gcloud sends booleans capitalized.
	code, body, _ = rawStatus(t, http.MethodGet, url+"/storage/v1/b/raw-bkt/o?softDeleted=True", "", nil)
	if code != http.StatusOK || strings.Contains(body, `"items"`) {
		t.Errorf("softDeleted=True = %d %s", code, body)
	}

	srcs := strings.Repeat(`{"name":"a.txt"},`, 33)
	code, body, _ = rawStatus(t, http.MethodPost, url+"/storage/v1/b/raw-bkt/o/c/compose",
		`{"sourceObjects":[`+strings.TrimSuffix(srcs, ",")+`]}`, nil)
	if code != http.StatusBadRequest || !strings.Contains(body, "exceeds the maximum (32)") {
		t.Errorf("33 sources = %d %s", code, body)
	}

	_, _, hdr := rawStatus(t, http.MethodPost, url+"/upload/storage/v1/b/raw-bkt/o?uploadType=resumable&name=r", "{}", nil)
	session := hdr.Get("Location")

	code, _, hdr = rawStatus(t, http.MethodPut, session, "", map[string]string{"Content-Range": "bytes */*"})
	if code != http.StatusPermanentRedirect || hdr.Get("Range") != "" {
		t.Errorf("empty status probe = %d Range %q", code, hdr.Get("Range"))
	}

	if code, _, _ = rawStatus(t, http.MethodDelete, session, "", nil); code != 499 {
		t.Errorf("cancel = %d, want 499", code)
	}

	_, _, hdr = rawStatus(t, http.MethodOptions, url+"/raw-bkt/a.txt", "",
		map[string]string{"Origin": "http://x", "Access-Control-Request-Method": "GET"})
	if hdr.Get("Access-Control-Allow-Origin") != "http://x" {
		t.Errorf("preflight headers = %v", hdr)
	}
}

const testKMSKey = "projects/p/locations/us/keyRings/r/cryptoKeys/k"

// TestSDKClearDefaultKMSKey checks that clearing the default key removes the
// encryption block from the bucket.
func TestSDKClearDefaultKMSKey(t *testing.T) {
	ctx := context.Background()
	c, url := newParityClient(t)
	b := parityBucket(t, c, "kms-bkt", &storage.BucketAttrs{Encryption: &storage.BucketEncryption{DefaultKMSKeyName: testKMSKey}})

	attrs, err := b.Attrs(ctx)
	if err != nil {
		t.Fatal(err)
	}

	if attrs.Encryption == nil || attrs.Encryption.DefaultKMSKeyName != testKMSKey {
		t.Fatalf("encryption after create = %+v", attrs.Encryption)
	}

	if _, err = b.Update(ctx, storage.BucketAttrsToUpdate{Encryption: &storage.BucketEncryption{}}); err != nil {
		t.Fatal(err)
	}

	if _, body, _ := rawStatus(t, http.MethodGet, url+"/storage/v1/b/kms-bkt", "", nil); strings.Contains(body, `"encryption"`) {
		t.Errorf("encryption still present after clearing the key: %s", body)
	}
}

// TestRawEncryptionPatchSemantics checks that a PATCH merges into the
// encryption settings while a PUT replaces them.
func TestRawEncryptionPatchSemantics(t *testing.T) {
	c, url := newParityClient(t)
	parityBucket(t, c, "enc-bkt", nil)

	const (
		withKey     = `"defaultKmsKeyName":"` + testKMSKey + `"`
		enforcement = `"googleManagedEncryptionEnforcementConfig":{"restrictionMode":"FullyRestricted"}`
	)

	for _, step := range []struct{ name, method, body, want string }{
		{"set both", http.MethodPatch, `{"encryption":{` + withKey + `,` + enforcement + `}}`, `"encryption":{` + withKey + `,` + enforcement + `}`},
		{"unrelated patch", http.MethodPatch, `{"labels":{"a":"b"}}`, `"encryption":{` + withKey + `,` + enforcement + `}`},
		{"clear only the key", http.MethodPatch, `{"encryption":{"defaultKmsKeyName":null}}`, `"encryption":{` + enforcement + `}`},
		{"replace", http.MethodPut, `{"encryption":{` + withKey + `}}`, `"encryption":{` + withKey + `}`},
		{"clear with an empty name", http.MethodPatch, `{"encryption":{"defaultKmsKeyName":""}}`, ""},
		{"set again", http.MethodPatch, `{"encryption":{` + withKey + `}}`, `"encryption":{` + withKey + `}`},
		{"null block", http.MethodPatch, `{"encryption":null}`, ""},
		{"set before update", http.MethodPatch, `{"encryption":{` + withKey + `}}`, `"encryption":{` + withKey + `}`},
		{"update without encryption", http.MethodPut, `{}`, ""},
	} {
		if code, body, _ := rawStatus(t, step.method, url+"/storage/v1/b/enc-bkt", step.body, nil); code != http.StatusOK {
			t.Fatalf("%s: %d %s", step.name, code, body)
		}

		_, body, _ := rawStatus(t, http.MethodGet, url+"/storage/v1/b/enc-bkt", "", nil)
		if step.want == "" && strings.Contains(body, `"encryption"`) || !strings.Contains(body, step.want) {
			t.Errorf("%s: got %s, want %q", step.name, body, step.want)
		}
	}
}

// TestDefaultKMSKeyNameValidation checks that a default key that is not a Cloud
// KMS key resource name is rejected on insert, patch and update, and that the
// rejected request changes nothing.
func TestDefaultKMSKeyNameValidation(t *testing.T) {
	ctx := context.Background()
	c, url := newParityClient(t)
	b := parityBucket(t, c, "kms-name", nil)

	_, err := b.Update(ctx, storage.BucketAttrsToUpdate{Encryption: &storage.BucketEncryption{DefaultKMSKeyName: "not-a-kms-key"}})
	wantAPIError(t, err, http.StatusBadRequest, "cloudKmsBadKey")

	if err != nil && !strings.Contains(err.Error(), "'not-a-kms-key'") {
		t.Errorf("message does not name the bad key: %v", err)
	}

	const bucket = "/storage/v1/b/kms-name"

	for name, key := range map[string]string{
		"leading slash":  `"/` + testKMSKey + `"`,
		"trailing slash": `"` + testKMSKey + `/"`,
		"key version":    `"` + testKMSKey + `/cryptoKeyVersions/1"`,
		"empty segment":  `"projects/p/locations/us/keyRings//cryptoKeys/k"`,
		"bad character":  `"projects/p/locations/us/keyRings/r/cryptoKeys/k k"`,
		"long key id":    `"projects/p/locations/us/keyRings/r/cryptoKeys/` + strings.Repeat("k", 64) + `"`,
		"not a string":   `123`,
		"project space":  `"projects/bad project/locations/us/keyRings/r/cryptoKeys/k"`,
		"project case":   `"projects/Proj/locations/us/keyRings/r/cryptoKeys/k"`,
		"project hyphen": `"projects/proj-/locations/us/keyRings/r/cryptoKeys/k"`,
		"project length": `"projects/` + strings.Repeat("p", 31) + `/locations/us/keyRings/r/cryptoKeys/k"`,
		"empty domain":   `"projects/:proj/locations/us/keyRings/r/cryptoKeys/k"`,
	} {
		body := `{"labels":{"a":"b"},"encryption":{"defaultKmsKeyName":` + key + `}}`

		for _, method := range []string{http.MethodPatch, http.MethodPut} {
			if code, resp, _ := rawStatus(t, method, url+bucket, body, nil); code != http.StatusBadRequest {
				t.Errorf("%s %s: got %d %s, want 400", method, name, code, resp)
			}
		}
	}

	_, body, _ := rawStatus(t, http.MethodGet, url+bucket, "", nil)
	if strings.Contains(body, `"encryption"`) || strings.Contains(body, `"labels"`) {
		t.Errorf("a rejected update changed the bucket: %s", body)
	}

	for _, key := range []string{"not-a-kms-key", "projects/bad project/locations/us/keyRings/r/cryptoKeys/k"} {
		code, body, _ := rawStatus(t, http.MethodPost, url+"/storage/v1/b?project=p1",
			`{"name":"kms-insert","encryption":{"defaultKmsKeyName":"`+key+`"}}`, nil)
		if code != http.StatusBadRequest {
			t.Errorf("insert %q: got %d %s, want 400", key, code, body)
		}

		if code, _, _ = rawStatus(t, http.MethodGet, url+"/storage/v1/b/kms-insert", "", nil); code != http.StatusNotFound {
			t.Errorf("a rejected insert left the bucket behind: %d", code)
		}
	}

	for _, key := range []string{
		testKMSKey,
		"projects/123456789012/locations/us/keyRings/r/cryptoKeys/k",
		"projects/my-project-1/locations/global/keyRings/r/cryptoKeys/k",
		"projects/example.com:proj/locations/us-east1/keyRings/My_Ring-1/cryptoKeys/" + strings.Repeat("K", 63),
	} {
		attrs, err := b.Update(ctx, storage.BucketAttrsToUpdate{Encryption: &storage.BucketEncryption{DefaultKMSKeyName: key}})
		if err != nil || attrs.Encryption == nil || attrs.Encryption.DefaultKMSKeyName != key {
			t.Errorf("valid key %q: %+v %v", key, attrs, err)
		}
	}
}

// TestRawEncryptionUnknownField checks that a field the encryption resource
// does not have is not stored.
func TestRawEncryptionUnknownField(t *testing.T) {
	c, url := newParityClient(t)
	parityBucket(t, c, "enc-unknown", nil)

	const bucket = "/storage/v1/b/enc-unknown"

	rawStatus(t, http.MethodPatch, url+bucket, `{"encryption":{"defaultKmsKeyName":"`+testKMSKey+`","bogus":123}}`, nil)

	_, body, _ := rawStatus(t, http.MethodGet, url+bucket, "", nil)
	if !strings.Contains(body, `"encryption":{"defaultKmsKeyName":"`+testKMSKey+`"}`) {
		t.Errorf("encryption = %s, want only the key", body)
	}
}
