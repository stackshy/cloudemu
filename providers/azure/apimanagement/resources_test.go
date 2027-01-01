package apimanagement_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/azure/apimanagement"
	"github.com/stackshy/cloudemu/v2/services/apimanagement/driver"
)

func put(
	m *apimanagement.Mock, key, name, body string, merge bool,
) (driver.ChildResource, bool, error) {
	return m.PutResource(context.Background(), sub, rg, "res1", key, name, json.RawMessage(body), "", merge)
}

func wantInvalid(t *testing.T, what string, err error) {
	t.Helper()

	if err == nil || !cerrors.IsInvalidArgument(err) {
		t.Fatalf("%s: err = %v, want InvalidArgument", what, err)
	}
}

// TestResourceValidationAndDefaults checks the per-kind rules and the defaults
// each collection applies on write.
func TestResourceValidationAndDefaults(t *testing.T) {
	m, _ := newMock()
	create(t, m, "res1")

	_, _, err := put(m, "apis", "a", `{"path":"a"}`, false)
	wantInvalid(t, "api without displayName", err)

	_, _, err = put(m, "apis", "a", `{"displayName":"A"}`, false)
	wantInvalid(t, "api without path", err)

	_, _, err = put(m, "apis", "a", `{"displayName":"A","path":"a","protocols":["ftp"]}`, false)
	wantInvalid(t, "api bad protocol", err)

	_, _, err = put(m, "apis", "a", `{"displayName":"A","path":"a","format":"openapi","value":"{}"}`, false)
	wantInvalid(t, "api import", err)

	_, _, err = put(m, "apis", "bad:id", `{"displayName":"A","path":"a"}`, false)
	wantInvalid(t, "api bad id", err)

	r, created, err := put(m, "apis", "a", `{"displayName":"A","path":"a"}`, false)
	if err != nil || !created {
		t.Fatalf("create api: created=%v err=%v", created, err)
	}

	if !strings.Contains(string(r.Properties), `"apiRevision":"1"`) || !strings.Contains(string(r.Properties), `"protocols":["https"]`) {
		t.Fatalf("api defaults missing: %s", r.Properties)
	}

	// PATCH of a missing resource is NotFound, of an existing one merges.
	if _, _, err = put(m, "apis", "zz", `{"displayName":"Z"}`, true); !cerrors.IsNotFound(err) {
		t.Fatalf("patch missing = %v, want NotFound", err)
	}

	r, created, err = put(m, "apis", "a", `{"description":"d"}`, true)
	if err != nil || created || !strings.Contains(string(r.Properties), `"displayName":"A"`) {
		t.Fatalf("patch api = %s created=%v err=%v", r.Properties, created, err)
	}

	_, _, err = put(m, "backends", "b", `{"url":"https://x.test","protocol":"grpc"}`, false)
	wantInvalid(t, "backend protocol", err)

	_, _, err = put(m, "loggers", "l", `{"loggerType":"applicationInsights"}`, false)
	wantInvalid(t, "logger without credentials", err)

	_, _, err = put(m, "namedValues", "n", `{"displayName":"n"}`, false)
	wantInvalid(t, "named value without value", err)

	_, _, err = put(m, "namedValues", "n", `{"displayName":"n","value":"1","keyVault":{}}`, false)
	wantInvalid(t, "named value with value and keyVault", err)

	_, _, err = put(m, "apis/a/operations", "op", `{"displayName":"o","method":"GET"}`, false)
	wantInvalid(t, "operation without urlTemplate", err)

	_, _, err = put(m, "apis/a/policies", "other", `{"value":"<policies/>"}`, false)
	wantInvalid(t, "policy name", err)

	_, _, err = put(m, "apis/a/policies", "policy", `{"value":"<policies>"}`, false)
	wantInvalid(t, "policy malformed xml", err)

	_, _, err = put(m, "widgets", "w", `{}`, false)
	wantInvalid(t, "unknown collection", err)
}

// TestResourcesSurviveSnapshotAndSoftDelete: created children are part of the
// snapshot and come back with a soft-deleted service that is recovered.
func TestResourcesSurviveSnapshotAndSoftDelete(t *testing.T) {
	m, _ := newMock()
	create(t, m, "res1")

	if _, _, err := put(m, "backends", "b", `{"url":"https://x.test","protocol":"http"}`, false); err != nil {
		t.Fatal(err)
	}

	if _, _, err := put(m, "apis", "a", `{"displayName":"A","path":"a"}`, false); err != nil {
		t.Fatal(err)
	}

	if _, _, err := put(m, "apis/a/operations", "op", `{"displayName":"o","method":"get","urlTemplate":"/x"}`, false); err != nil {
		t.Fatal(err)
	}

	snap, err := snapshottest.Take(context.Background(), m, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	m2, _ := newMock()
	if err = m2.Restore(context.Background(), snap); err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct{ key, name string }{{"backends", "b"}, {"apis", "a"}, {"apis/a/operations", "op"}} {
		if _, err = m2.GetResource(context.Background(), sub, rg, "res1", c.key, c.name); err != nil {
			t.Fatalf("restored %s/%s: %v", c.key, c.name, err)
		}
	}

	// Deleting the API removes what hangs under it.
	if _, err = m2.DeleteResource(context.Background(), sub, rg, "res1", "apis", "a", ""); err != nil {
		t.Fatal(err)
	}

	if _, err = m2.GetResource(context.Background(), sub, rg, "res1", "apis/a/operations", "op"); !cerrors.IsNotFound(err) {
		t.Fatalf("operation after api delete = %v, want NotFound", err)
	}

	// Soft delete then purge removes the children with the service.
	if _, err = m2.DeleteServiceIfMatch(context.Background(), sub, rg, "res1", ""); err != nil {
		t.Fatal(err)
	}

	if _, err = m2.GetResource(context.Background(), sub, rg, "res1", "backends", "b"); !cerrors.IsNotFound(err) {
		t.Fatalf("backend of deleted service = %v, want NotFound", err)
	}
}
