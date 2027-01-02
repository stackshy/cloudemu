package gcs_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"cloud.google.com/go/storage"
)

func TestSDKUploadChecksumValidation(t *testing.T) {
	ctx := context.Background()
	c, _ := newParityClient(t)
	b := parityBucket(t, c, "sum-bkt", nil)

	w := b.Object("a").NewWriter(ctx)
	w.MD5 = make([]byte, 16)
	_, _ = io.WriteString(w, "hello")
	wantAPIError(t, w.Close(), http.StatusBadRequest, "invalid")

	w = b.Object("a").NewWriter(ctx)
	w.CRC32C, w.SendCRC32C = 1, true
	_, _ = io.WriteString(w, "hello")
	wantAPIError(t, w.Close(), http.StatusBadRequest, "invalid")

	if _, err := b.Object("a").Attrs(ctx); err == nil {
		t.Fatal("rejected upload must not create the object")
	}

	// Chunked (resumable) upload with a wrong digest.
	w = b.Object("big").NewWriter(ctx)
	w.ChunkSize = 256 * 1024
	w.MD5 = make([]byte, 16)
	_, err := io.WriteString(w, strings.Repeat("x", 600*1024))

	if err == nil {
		err = w.Close()
	}

	wantAPIError(t, err, http.StatusBadRequest, "invalid")
}

// A resumable upload keeps the preconditions sent when the session started.
func TestSDKResumableKeepsPreconditions(t *testing.T) {
	ctx := context.Background()
	c, _ := newParityClient(t)
	b := parityBucket(t, c, "pre-bkt", nil)
	write(t, b.Object("a"), "original")

	w := b.Object("a").If(storage.Conditions{DoesNotExist: true}).NewWriter(ctx)
	w.ChunkSize = 256 * 1024

	_, err := io.WriteString(w, strings.Repeat("x", 600*1024))
	if err == nil {
		err = w.Close()
	}

	wantAPIError(t, err, http.StatusPreconditionFailed, "conditionNotMet")
}

func TestSDKCopyPreconditionsAndOverrides(t *testing.T) {
	ctx := context.Background()
	c, _ := newParityClient(t)
	b := parityBucket(t, c, "copy-bkt", nil)
	src := write(t, b.Object("src"), "payload")
	write(t, b.Object("dst"), "keep")

	_, err := b.Object("dst").If(storage.Conditions{DoesNotExist: true}).CopierFrom(b.Object("src")).Run(ctx)
	wantAPIError(t, err, http.StatusPreconditionFailed, "conditionNotMet")

	_, err = b.Object("new").CopierFrom(b.Object("src").If(storage.Conditions{GenerationMatch: src.Generation + 100})).Run(ctx)
	wantAPIError(t, err, http.StatusPreconditionFailed, "conditionNotMet")

	cp := b.Object("new").CopierFrom(b.Object("src"))
	cp.ContentType, cp.Metadata = "text/csv", map[string]string{"k": "v"}

	got, err := cp.Run(ctx)
	if err != nil {
		t.Fatal(err)
	}

	if got.ContentType != "text/csv" || got.Metadata["k"] != "v" || got.Size != 7 {
		t.Fatalf("copy = %+v", got)
	}

	// Copy of an old generation.
	vb := parityBucket(t, c, "ver-bkt", &storage.BucketAttrs{VersioningEnabled: true})
	old := write(t, vb.Object("o"), "v1")
	write(t, vb.Object("o"), "version-2")

	got, err = vb.Object("restored").CopierFrom(vb.Object("o").Generation(old.Generation)).Run(ctx)
	if err != nil || got.Size != 2 {
		t.Fatalf("sourceGeneration copy = %+v %v", got, err)
	}
}

// A cross-class rewrite with maxBytesRewrittenPerCall takes several calls.
func TestRewriteToken(t *testing.T) {
	ctx := context.Background()
	c, url := newParityClient(t)
	b := parityBucket(t, c, "rw-bkt", nil)
	write(t, b.Object("big"), strings.Repeat("x", 3<<20))

	call := url + "/storage/v1/b/rw-bkt/o/big/rewriteTo/b/rw-bkt/o/cold?maxBytesRewrittenPerCall=1048576"
	token, calls := "", 0

	for {
		code, body, _ := rawStatus(t, http.MethodPost, call+token, `{"storageClass":"COLDLINE"}`, nil)
		if code != http.StatusOK {
			t.Fatalf("rewrite = %d %s", code, body)
		}

		var out struct {
			Done         bool   `json:"done"`
			RewriteToken string `json:"rewriteToken"`
		}

		if err := json.Unmarshal([]byte(body), &out); err != nil {
			t.Fatal(err)
		}

		calls++

		if out.Done {
			break
		}

		token = "&rewriteToken=" + out.RewriteToken
	}

	got, err := b.Object("cold").Attrs(ctx)
	if err != nil || calls != 3 || got.StorageClass != "COLDLINE" || got.Size != 3<<20 {
		t.Fatalf("calls=%d attrs=%+v %v", calls, got, err)
	}
}

func TestSDKComposeLimitsAndPreconditions(t *testing.T) {
	ctx := context.Background()
	c, _ := newParityClient(t)
	b := parityBucket(t, c, "cmp-bkt", nil)
	a := write(t, b.Object("a"), "a")

	many := make([]*storage.ObjectHandle, 33)
	for i := range many {
		many[i] = b.Object("a")
	}

	// The client refuses more than 32 itself, so send exactly 32 here; the
	// server limit is covered by the raw request test.
	got, err := b.Object("c").ComposerFrom(many[:32]...).Run(ctx)
	if err != nil || got.ComponentCount != 32 || len(got.MD5) != 0 {
		t.Fatalf("compose = %+v %v", got, err)
	}

	again, err := b.Object("cc").ComposerFrom(b.Object("c"), b.Object("a")).Run(ctx)
	if err != nil || again.ComponentCount != 33 {
		t.Fatalf("composite of composite = %+v %v", again, err)
	}

	_, err = b.Object("d").ComposerFrom(b.Object("a").If(storage.Conditions{GenerationMatch: a.Generation + 1})).Run(ctx)
	wantAPIError(t, err, http.StatusPreconditionFailed, "conditionNotMet")
}

// Concurrent create-if-absent writes and composes: exactly one wins each.
func TestSDKConcurrentPreconditions(t *testing.T) {
	ctx := context.Background()
	c, _ := newParityClient(t)
	b := parityBucket(t, c, "race-bkt", nil)
	write(t, b.Object("a"), "a")

	const writers = 8

	var (
		wg            sync.WaitGroup
		puts, compose = make([]error, writers), make([]error, writers)
	)

	for i := range writers {
		wg.Add(1)

		go func() {
			defer wg.Done()

			w := b.Object("once").If(storage.Conditions{DoesNotExist: true}).NewWriter(ctx)
			_, _ = io.WriteString(w, "x")
			puts[i] = w.Close()

			_, compose[i] = b.Object("composed").If(storage.Conditions{DoesNotExist: true}).
				ComposerFrom(b.Object("a")).Run(ctx)
		}()
	}

	wg.Wait()

	for name, errs := range map[string][]error{"put": puts, "compose": compose} {
		won := 0

		for _, err := range errs {
			if err == nil {
				won++
				continue
			}

			wantAPIError(t, err, http.StatusPreconditionFailed, "conditionNotMet")
		}

		if won != 1 {
			t.Errorf("%s winners = %d, want 1", name, won)
		}
	}
}

func TestSDKCustomerSuppliedKey(t *testing.T) {
	ctx := context.Background()
	c, _ := newParityClient(t)
	b := parityBucket(t, c, "csek-bkt", nil)
	key := []byte("0123456789abcdef0123456789abcdef")
	other := []byte("abcdef0123456789abcdef0123456789")

	o := b.Object("secret").Key(key)
	written := write(t, o, "top secret")

	sum := sha256.Sum256(key)
	if written.CustomerKeySHA256 != base64.StdEncoding.EncodeToString(sum[:]) {
		t.Fatalf("CustomerKeySHA256 = %q", written.CustomerKeySHA256)
	}

	rd, err := o.NewReader(ctx)
	if err != nil {
		t.Fatal(err)
	}

	data, _ := io.ReadAll(rd)
	if string(data) != "top secret" {
		t.Fatalf("data = %q", data)
	}

	plain, err := b.Object("secret").Attrs(ctx)
	if err != nil || len(plain.MD5) != 0 || plain.CRC32C != 0 {
		t.Fatalf("attrs without key must hide hashes: %+v %v", plain, err)
	}

	if with, err := o.Attrs(ctx); err != nil || len(with.MD5) == 0 {
		t.Fatalf("attrs with key: %+v %v", with, err)
	}

	for name, h := range map[string]*storage.ObjectHandle{"missing": b.Object("secret"), "wrong": b.Object("secret").Key(other)} {
		if _, err := h.NewReader(ctx); err == nil {
			t.Errorf("%s key: read succeeded", name)
		}
	}

	if _, err := b.Object("copy").CopierFrom(o).Run(ctx); err != nil {
		t.Fatalf("decrypting copy: %v", err)
	}

	_, err = b.Object("copy2").CopierFrom(b.Object("secret")).Run(ctx)
	wantAPIError(t, err, http.StatusBadRequest, "resourceIsEncryptedWithCustomerEncryptionKey")
}

// A rewrite applies the holds, ACL and retention its body carries, and copies
// none of them from the source.
func TestSDKRewriteBodyHoldsACLRetention(t *testing.T) {
	ctx := context.Background()
	c, _ := newParityClient(t)

	b := c.Bucket("hold-bkt").SetObjectRetention(true)
	if err := b.Create(ctx, "p1", nil); err != nil {
		t.Fatal(err)
	}

	write(t, b.Object("src"), "v")

	until := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	cp := b.Object("dst").CopierFrom(b.Object("src"))
	cp.ContentType, cp.TemporaryHold = "text/plain", true
	cp.Retention = &storage.ObjectRetention{Mode: "Unlocked", RetainUntil: until}
	cp.ACL = []storage.ACLRule{{Entity: storage.AllAuthenticatedUsers, Role: storage.RoleReader}}

	got, err := cp.Run(ctx)
	if err != nil {
		t.Fatal(err)
	}

	if !got.TemporaryHold || got.Retention == nil || !got.Retention.RetainUntil.Equal(until) ||
		len(got.ACL) != 1 || got.ACL[0].Entity != storage.AllAuthenticatedUsers {
		t.Fatalf("rewrite attrs = hold %v retention %+v acl %+v", got.TemporaryHold, got.Retention, got.ACL)
	}

	plain, err := b.Object("plain").CopierFrom(b.Object("dst")).Run(ctx)
	if err != nil || plain.TemporaryHold || plain.Retention != nil {
		t.Fatalf("plain copy = %+v %v", plain, err)
	}
}

func TestHeadHidesHashesWithoutKey(t *testing.T) {
	c, url := newParityClient(t)
	b := parityBucket(t, c, "head-bkt", nil)
	key := []byte("0123456789abcdef0123456789abcdef")
	write(t, b.Object("s").Key(key), "secret")

	_, _, hdr := rawStatus(t, http.MethodHead, url+"/head-bkt/s", "", nil)
	if got := hdr.Get("X-Goog-Hash"); got != "" {
		t.Errorf("X-Goog-Hash without key = %q", got)
	}

	sum := sha256.Sum256(key)
	_, _, hdr = rawStatus(t, http.MethodHead, url+"/head-bkt/s", "", map[string]string{
		"X-Goog-Encryption-Algorithm":  "AES256",
		"X-Goog-Encryption-Key":        base64.StdEncoding.EncodeToString(key),
		"X-Goog-Encryption-Key-Sha256": base64.StdEncoding.EncodeToString(sum[:]),
	})
	if hdr.Get("X-Goog-Hash") == "" {
		t.Error("X-Goog-Hash with key missing")
	}
}

// TestObjectMalformedInt64Parameters checks that a generation or precondition
// that is not an integer fails the request instead of being ignored, which
// would run a guarded write or delete unconditionally.
func TestObjectMalformedInt64Parameters(t *testing.T) {
	g := newRawGCS(t)
	g.createBucket("int-params")
	g.upload("int-params", "k", "original")

	const (
		object  = "/storage/v1/b/int-params/o/k"
		upload  = "/upload/storage/v1/b/int-params/o?name=k&uploadType="
		rewrite = object + "/rewriteTo/b/int-params/o/copy"
		compose = "/storage/v1/b/int-params/o/k/compose"
	)

	check := func(method, path, param, body string) {
		t.Helper()

		sep := "?"
		if strings.Contains(path, "?") {
			sep = "&"
		}

		status, _, resp := g.do(method, path+sep+param+"=abc", body)
		if status != http.StatusBadRequest || !strings.Contains(resp, `"reason":"invalidParameter"`) ||
			!strings.Contains(resp, param) || !strings.Contains(resp, "'abc'") {
			t.Errorf("%s %s %s=abc: got %d %s, want 400 invalidParameter", method, path, param, status, resp)
		}
	}

	conditions := []string{"ifGenerationMatch", "ifGenerationNotMatch", "ifMetagenerationMatch", "ifMetagenerationNotMatch"}

	for _, param := range conditions {
		check(http.MethodPost, upload+"media", param, "changed")
		check(http.MethodPost, upload+"multipart", param, "changed")
		check(http.MethodPost, upload+"resumable", param, "")
		check(http.MethodPost, rewrite, param, "")
		check(http.MethodPost, compose, param, `{"sourceObjects":[{"name":"k"},{"name":"k"}]}`)
		check(http.MethodPost, object+"/restore?generation=1", param, "")
		check(http.MethodPatch, object, param, `{"contentType":"text/changed"}`)
	}

	for _, param := range append(conditions, "generation") {
		check(http.MethodGet, object, param, "")
		check(http.MethodGet, object+"?alt=media", param, "")
		check(http.MethodDelete, object, param, "")
	}

	check(http.MethodGet, object+"?softDeleted=true", "generation", "")
	check(http.MethodPost, object+"/restore", "generation", "")

	for _, param := range []string{
		"ifSourceGenerationMatch", "ifSourceGenerationNotMatch", "ifSourceMetagenerationMatch",
		"ifSourceMetagenerationNotMatch", "sourceGeneration", "maxBytesRewrittenPerCall",
	} {
		check(http.MethodPost, rewrite, param, "")
	}

	resp, body := g.send(http.MethodGet, "/int-params/k", map[string]string{"X-Goog-If-Generation-Match": "abc"})
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(strings.ToLower(body), "x-goog-if-generation-match") {
		t.Errorf("malformed header: got %d %s, want 400 naming the header", resp.StatusCode, body)
	}

	if resp, _ = g.send(http.MethodHead, "/int-params/k?generation=abc", nil); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("HEAD generation=abc: got %d, want 400", resp.StatusCode)
	}

	// Nothing above touched the object, and well-formed conditions still work.
	if status, _, data := g.do(http.MethodGet, object+"?alt=media&ifMetagenerationMatch=1", ""); status != http.StatusOK || data != "original" {
		t.Errorf("object after the rejected requests: %d %q, want 200 original", status, data)
	}

	if status, _, resp := g.do(http.MethodPost, upload+"media&ifGenerationMatch=0", "x"); status != http.StatusPreconditionFailed {
		t.Errorf("ifGenerationMatch=0 on a present object: got %d %s, want 412", status, resp)
	}

	if status, _, resp := g.do(http.MethodDelete, object+"?ifMetagenerationMatch=1", ""); status != http.StatusNoContent {
		t.Errorf("met delete condition: got %d %s, want 204", status, resp)
	}
}
