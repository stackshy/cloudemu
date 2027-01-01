// Package gcs_test: suite cell STORAGE / gcp / sdk-compat.
//
// Real cloud.google.com/go/storage journeys for the legacy ACL surfaces: bucket
// ACLs, default object ACLs, object ACLs, predefinedAcl, and the 400 real GCS
// answers while uniform bucket-level access is enabled.
package gcs_test

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"cloud.google.com/go/storage"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

func hasRule(rules []storage.ACLRule, entity storage.ACLEntity, role storage.ACLRole) bool {
	for _, r := range rules {
		if r.Entity == entity && r.Role == role {
			return true
		}
	}

	return false
}

// TestGCSBucketACLLifecycle drives set/list/delete on a bucket ACL and checks
// the project-team defaults a new bucket starts with.
func TestGCSBucketACLLifecycle(t *testing.T) {
	ctx, client := newStorageClient(t)
	bkt := client.Bucket("acl-bkt")

	if err := bkt.Create(ctx, e2eProject, nil); err != nil {
		t.Fatalf("Create: %v", err)
	}

	rules, err := bkt.ACL().List(ctx)
	if err != nil {
		t.Fatalf("ACL.List: %v", err)
	}

	owners := projectOwners(t, ctx, bkt)
	if !hasRule(rules, owners, storage.RoleOwner) {
		t.Errorf("new bucket ACL missing project-owners OWNER: %+v", rules)
	}

	if err = bkt.ACL().Set(ctx, "user-a@example.com", storage.RoleWriter); err != nil {
		t.Fatalf("ACL.Set: %v", err)
	}

	if err = bkt.ACL().Set(ctx, storage.AllUsers, storage.RoleReader); err != nil {
		t.Fatalf("ACL.Set allUsers: %v", err)
	}

	// Setting an existing entity replaces its role instead of duplicating it.
	if err = bkt.ACL().Set(ctx, "user-a@example.com", storage.RoleReader); err != nil {
		t.Fatalf("ACL.Set replace: %v", err)
	}

	rules, _ = bkt.ACL().List(ctx)
	if !hasRule(rules, "user-a@example.com", storage.RoleReader) || hasRule(rules, "user-a@example.com", storage.RoleWriter) {
		t.Errorf("role not replaced: %+v", rules)
	}

	if err = bkt.ACL().Delete(ctx, storage.AllUsers); err != nil {
		t.Fatalf("ACL.Delete: %v", err)
	}

	rules, _ = bkt.ACL().List(ctx)
	if hasRule(rules, storage.AllUsers, storage.RoleReader) {
		t.Errorf("allUsers still present after delete: %+v", rules)
	}

	attrs, err := bkt.Attrs(ctx)
	if err != nil {
		t.Fatalf("Attrs: %v", err)
	}

	if !hasRule(attrs.ACL, "user-a@example.com", storage.RoleReader) {
		t.Errorf("Attrs.ACL (projection=full) missing entry: %+v", attrs.ACL)
	}
}

func TestGCSBucketACLValidation(t *testing.T) {
	ctx, client := newStorageClient(t)
	bkt := client.Bucket("acl-valid")

	if err := bkt.Create(ctx, e2eProject, nil); err != nil {
		t.Fatalf("Create: %v", err)
	}

	assertHTTPStatus(t, bkt.ACL().Set(ctx, "bogus-entity", storage.RoleReader), http.StatusBadRequest)
	assertHTTPStatus(t, bkt.ACL().Set(ctx, "project-nobody-123", storage.RoleReader), http.StatusBadRequest)
	assertHTTPStatus(t, bkt.ACL().Set(ctx, storage.AllUsers, "ADMIN"), http.StatusBadRequest)
	assertHTTPStatus(t, bkt.ACL().Delete(ctx, "user-missing@example.com"), http.StatusNotFound)
	assertHTTPStatus(t, client.Bucket("no-such-bucket").ACL().Set(ctx, storage.AllUsers, storage.RoleReader), http.StatusNotFound)

	// WRITER is a bucket-only role; default object ACLs accept OWNER and READER.
	assertHTTPStatus(t, bkt.DefaultObjectACL().Set(ctx, storage.AllUsers, storage.RoleWriter), http.StatusBadRequest)
}

func TestGCSDefaultObjectACLAppliesToNewObjects(t *testing.T) {
	ctx, client := newStorageClient(t)
	bkt := client.Bucket("acl-default")

	if err := bkt.Create(ctx, e2eProject, nil); err != nil {
		t.Fatalf("Create: %v", err)
	}

	if err := bkt.DefaultObjectACL().Set(ctx, "domain-example.com", storage.RoleReader); err != nil {
		t.Fatalf("DefaultObjectACL.Set: %v", err)
	}

	putACLObject(t, bkt, "before.txt")

	// A later change to the default must not touch objects already written.
	if err := bkt.DefaultObjectACL().Delete(ctx, "domain-example.com"); err != nil {
		t.Fatalf("DefaultObjectACL.Delete: %v", err)
	}

	putACLObject(t, bkt, "after.txt")

	before, _ := bkt.Object("before.txt").ACL().List(ctx)
	if !hasRule(before, "domain-example.com", storage.RoleReader) {
		t.Errorf("before.txt did not inherit the default ACL: %+v", before)
	}

	after, _ := bkt.Object("after.txt").ACL().List(ctx)
	if hasRule(after, "domain-example.com", storage.RoleReader) {
		t.Errorf("after.txt inherited a deleted default ACL entry: %+v", after)
	}
}

func putACLObject(t *testing.T, bkt *storage.BucketHandle, name string) {
	t.Helper()

	w := bkt.Object(name).NewWriter(t.Context())
	if _, err := w.Write([]byte("data")); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}

	if err := w.Close(); err != nil {
		t.Fatalf("close %s: %v", name, err)
	}
}

func TestGCSObjectACLAndPredefined(t *testing.T) {
	ctx, client := newStorageClient(t)
	bkt := client.Bucket("acl-obj")

	if err := bkt.Create(ctx, e2eProject, nil); err != nil {
		t.Fatalf("Create: %v", err)
	}

	w := bkt.Object("pub/file.txt").NewWriter(ctx)
	w.PredefinedACL = "publicRead"

	if _, err := w.Write([]byte("hi")); err != nil {
		t.Fatalf("write: %v", err)
	}

	if err := w.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	obj := bkt.Object("pub/file.txt")

	rules, err := obj.ACL().List(ctx)
	if err != nil {
		t.Fatalf("object ACL.List: %v", err)
	}

	if !hasRule(rules, storage.AllUsers, storage.RoleReader) {
		t.Errorf("publicRead object missing allUsers READER: %+v", rules)
	}

	if err = obj.ACL().Set(ctx, "group-g@example.com", storage.RoleOwner); err != nil {
		t.Fatalf("object ACL.Set: %v", err)
	}

	if err = obj.ACL().Delete(ctx, storage.AllUsers); err != nil {
		t.Fatalf("object ACL.Delete: %v", err)
	}

	attrs, err := obj.Attrs(ctx)
	if err != nil {
		t.Fatalf("Attrs: %v", err)
	}

	if !hasRule(attrs.ACL, "group-g@example.com", storage.RoleOwner) || hasRule(attrs.ACL, storage.AllUsers, storage.RoleReader) {
		t.Errorf("Attrs.ACL = %+v", attrs.ACL)
	}

	assertHTTPStatus(t, client.Bucket("acl-obj").Object("missing").ACL().Set(ctx, storage.AllUsers, storage.RoleReader), http.StatusNotFound)

	bad := bkt.Object("bad.txt").NewWriter(ctx)
	bad.PredefinedACL = "notARealAcl"
	_, _ = bad.Write([]byte("x"))
	assertHTTPStatus(t, bad.Close(), http.StatusBadRequest)

	if _, err = bkt.Object("bad.txt").Attrs(ctx); err == nil {
		t.Error("object with a rejected predefinedAcl was still written")
	}
}

func TestGCSBucketPredefinedACLOnCreate(t *testing.T) {
	ctx, client := newStorageClient(t)
	bkt := client.Bucket("acl-predef")

	err := bkt.Create(ctx, e2eProject, &storage.BucketAttrs{
		PredefinedACL:              "publicRead",
		PredefinedDefaultObjectACL: "authenticatedRead",
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	rules, _ := bkt.ACL().List(ctx)
	if !hasRule(rules, storage.AllUsers, storage.RoleReader) {
		t.Errorf("publicRead bucket missing allUsers READER: %+v", rules)
	}

	def, _ := bkt.DefaultObjectACL().List(ctx)
	if !hasRule(def, storage.AllAuthenticatedUsers, storage.RoleReader) {
		t.Errorf("default object ACL missing allAuthenticatedUsers READER: %+v", def)
	}

	bad := client.Bucket("acl-predef-bad")
	assertHTTPStatus(t, bad.Create(ctx, e2eProject, &storage.BucketAttrs{PredefinedACL: "bogus"}), http.StatusBadRequest)

	if _, err = bad.Attrs(ctx); err == nil {
		t.Error("bucket with a rejected predefinedAcl was still created")
	}
}

// TestGCSACLRejectedUnderUniformBucketLevelAccess pins the 400 real GCS returns
// for every legacy ACL call while UBLA is on.
func TestGCSACLRejectedUnderUniformBucketLevelAccess(t *testing.T) {
	ctx, client := newStorageClient(t)
	bkt := client.Bucket("acl-ubla")

	err := bkt.Create(ctx, e2eProject, &storage.BucketAttrs{
		UniformBucketLevelAccess: storage.UniformBucketLevelAccess{Enabled: true},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	putACLObject(t, bkt, "o.txt")

	_, listErr := bkt.ACL().List(ctx)
	assertHTTPStatus(t, listErr, http.StatusBadRequest)
	assertHTTPStatus(t, bkt.ACL().Set(ctx, storage.AllUsers, storage.RoleReader), http.StatusBadRequest)
	assertHTTPStatus(t, bkt.DefaultObjectACL().Set(ctx, storage.AllUsers, storage.RoleReader), http.StatusBadRequest)
	assertHTTPStatus(t, bkt.Object("o.txt").ACL().Set(ctx, storage.AllUsers, storage.RoleReader), http.StatusBadRequest)

	w := bkt.Object("p.txt").NewWriter(ctx)
	w.PredefinedACL = "publicRead"
	_, _ = w.Write([]byte("x"))
	assertHTTPStatus(t, w.Close(), http.StatusBadRequest)

	assertHTTPStatus(t, client.Bucket("acl-ubla-create").Create(ctx, e2eProject, &storage.BucketAttrs{
		PredefinedACL:            "publicRead",
		UniformBucketLevelAccess: storage.UniformBucketLevelAccess{Enabled: true},
	}), http.StatusBadRequest)
}

// TestGCSACLRESTUpdatePatch covers PUT/PATCH on one entry through raw REST, the
// verbs the Terraform provider uses and the Go client does not expose.
func TestGCSACLRESTUpdatePatch(t *testing.T) {
	cloudP := cloudemu.NewGCP(config.WithGCPProjects("p"))
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{Storage: cloudP.GCS}))

	t.Cleanup(ts.Close)

	do := func(method, path, body string) (int, string) {
		req, err := http.NewRequestWithContext(t.Context(), method, ts.URL+"/storage/v1"+path, bytes.NewBufferString(body))
		if err != nil {
			t.Fatal(err)
		}

		req.Header.Set("Content-Type", "application/json")

		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}

		defer resp.Body.Close()

		b, _ := io.ReadAll(resp.Body)

		return resp.StatusCode, string(b)
	}

	if code, _ := do(http.MethodPost, "/b?project=p", `{"name":"rest-acl"}`); code != http.StatusOK {
		t.Fatalf("create bucket: %d", code)
	}

	if code, body := do(http.MethodPost, "/b/rest-acl/acl", `{"entity":"user-u@example.com","role":"READER"}`); code != http.StatusOK {
		t.Fatalf("insert: %d %s", code, body)
	}

	code, body := do(http.MethodPut, "/b/rest-acl/acl/user-u@example.com", `{"role":"OWNER"}`)
	if code != http.StatusOK || !bytes.Contains([]byte(body), []byte(`"role":"OWNER"`)) {
		t.Fatalf("update: %d %s", code, body)
	}

	code, body = do(http.MethodPatch, "/b/rest-acl/acl/user-u@example.com", `{"role":"WRITER"}`)
	if code != http.StatusOK || !bytes.Contains([]byte(body), []byte(`"role":"WRITER"`)) {
		t.Fatalf("patch: %d %s", code, body)
	}

	if code, _ = do(http.MethodPatch, "/b/rest-acl/acl/user-nobody@example.com", `{}`); code != http.StatusBadRequest {
		t.Errorf("patch of a missing entity with no role = %d, want 400", code)
	}

	if code, _ = do(http.MethodGet, "/b/rest-acl/defaultObjectAcl/project-owners-"+cloudP.ResourceManager.NumberForID("p"), ""); code != http.StatusOK {
		t.Errorf("get default object ACL entry = %d, want 200", code)
	}

	if code, _ = do(http.MethodDelete, "/b/rest-acl/acl/user-u@example.com", ""); code != http.StatusNoContent {
		t.Errorf("delete = %d, want 204", code)
	}

	if code, _ = do(http.MethodGet, "/b/rest-acl/acl/user-u@example.com", ""); code != http.StatusNotFound {
		t.Errorf("get after delete = %d, want 404", code)
	}
}
