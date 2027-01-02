package gcs_test

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"cloud.google.com/go/storage"
	"google.golang.org/api/googleapi"
)

// TestGCSBucketLocationStorageClass proves a bucket created with a non-default
// location/storage class reads them back (instead of a hardcoded US/STANDARD)
// so IaC tools don't see perpetual drift.
func TestGCSBucketLocationStorageClass(t *testing.T) {
	ctx, client := newStorageClient(t)

	bkt := client.Bucket("eu-nearline")
	if err := bkt.Create(ctx, e2eProject, &storage.BucketAttrs{Location: "EU", StorageClass: "NEARLINE"}); err != nil {
		t.Fatalf("Create: %v", err)
	}

	a, err := bkt.Attrs(ctx)
	if err != nil {
		t.Fatalf("Attrs: %v", err)
	}

	if a.Location != "EU" {
		t.Errorf("Location = %q, want EU", a.Location)
	}

	if a.StorageClass != "NEARLINE" {
		t.Errorf("StorageClass = %q, want NEARLINE", a.StorageClass)
	}

	if a.LocationType != "multi-region" {
		t.Errorf("LocationType = %q, want multi-region", a.LocationType)
	}
}

// TestGCSBucketLifecyclePersists proves a lifecycle rule set via Update is
// persisted and read back, instead of being accepted-and-dropped.
func TestGCSBucketLifecyclePersists(t *testing.T) {
	ctx, client := newStorageClient(t)
	bkt := mustCreateBucket(t, ctx, client, "lifecycle-cfg")

	lc := storage.Lifecycle{Rules: []storage.LifecycleRule{{
		Action:    storage.LifecycleAction{Type: storage.DeleteAction},
		Condition: storage.LifecycleCondition{AgeInDays: 30},
	}}}

	if _, err := bkt.Update(ctx, storage.BucketAttrsToUpdate{Lifecycle: &lc}); err != nil {
		t.Fatalf("update lifecycle: %v", err)
	}

	a, err := bkt.Attrs(ctx)
	if err != nil {
		t.Fatalf("Attrs: %v", err)
	}

	if len(a.Lifecycle.Rules) != 1 {
		t.Fatalf("lifecycle rules = %d, want 1", len(a.Lifecycle.Rules))
	}

	rule := a.Lifecycle.Rules[0]
	if rule.Action.Type != storage.DeleteAction {
		t.Errorf("action = %q, want Delete", rule.Action.Type)
	}

	if rule.Condition.AgeInDays != 30 {
		t.Errorf("age = %d, want 30", rule.Condition.AgeInDays)
	}
}

// TestGCSBucketIAM proves bucket IAM (get/set/testPermissions) is served
// (previously a 404), so google_storage_bucket_iam_* works.
func TestGCSBucketIAM(t *testing.T) {
	ctx, client := newStorageClient(t)
	bkt := mustCreateBucket(t, ctx, client, "iam-cfg")

	handle := bkt.IAM()

	policy, err := handle.Policy(ctx)
	if err != nil {
		t.Fatalf("IAM().Policy failed (was 404 before the fix): %v", err)
	}

	policy.Add("user:alice@example.com", "roles/storage.objectViewer")

	if err := handle.SetPolicy(ctx, policy); err != nil {
		t.Fatalf("SetPolicy: %v", err)
	}

	got, err := handle.Policy(ctx)
	if err != nil {
		t.Fatalf("Policy after set: %v", err)
	}

	if !got.HasRole("user:alice@example.com", "roles/storage.objectViewer") {
		t.Errorf("IAM policy did not round-trip the binding: %+v", got)
	}

	perms, err := handle.TestPermissions(ctx, []string{"storage.objects.get"})
	if err != nil {
		t.Fatalf("TestPermissions: %v", err)
	}

	if len(perms) != 1 || perms[0] != "storage.objects.get" {
		t.Errorf("TestPermissions = %v, want [storage.objects.get]", perms)
	}
}

// TestGCSBucketMetageneration proves buckets carry a non-zero metageneration
// that increases on each configuration change (was metageneration=0 before).
func TestGCSBucketMetageneration(t *testing.T) {
	ctx, client := newStorageClient(t)
	bkt := mustCreateBucket(t, ctx, client, "metagen")

	a, err := bkt.Attrs(ctx)
	if err != nil {
		t.Fatalf("Attrs: %v", err)
	}

	if a.MetaGeneration < 1 {
		t.Errorf("MetaGeneration = %d, want >= 1", a.MetaGeneration)
	}

	if _, err := bkt.Update(ctx, storage.BucketAttrsToUpdate{VersioningEnabled: true}); err != nil {
		t.Fatalf("update: %v", err)
	}

	a2, err := bkt.Attrs(ctx)
	if err != nil {
		t.Fatalf("Attrs after update: %v", err)
	}

	if a2.MetaGeneration <= a.MetaGeneration {
		t.Errorf("MetaGeneration did not increase after a patch: %d -> %d", a.MetaGeneration, a2.MetaGeneration)
	}
}

// TestGCSBucketProjectNumber proves the bucket resource carries a
// projectNumber, a field real GCS always sets on every bucket (previously
// absent from the wire response entirely).
func TestGCSBucketProjectNumber(t *testing.T) {
	ctx, client := newStorageClient(t)
	bkt := mustCreateBucket(t, ctx, client, "projnum")

	a, err := bkt.Attrs(ctx)
	if err != nil {
		t.Fatalf("Attrs: %v", err)
	}

	if a.ProjectNumber == 0 {
		t.Errorf("ProjectNumber = 0, want a non-zero projectNumber")
	}
}

// TestGCSBucketPatchMetagenerationPrecondition proves Buckets.patch/update
// honors ifMetagenerationMatch/ifMetagenerationNotMatch (previously silently
// ignored, applying the update regardless of a stale metageneration).
func TestGCSBucketPatchMetagenerationPrecondition(t *testing.T) {
	ctx, client := newStorageClient(t)
	bkt := mustCreateBucket(t, ctx, client, "bucket-precond")

	a, err := bkt.Attrs(ctx)
	if err != nil {
		t.Fatalf("Attrs: %v", err)
	}

	// A stale ifMetagenerationMatch must fail with 412, and must not apply
	// the update.
	_, err = bkt.If(storage.BucketConditions{MetagenerationMatch: a.MetaGeneration + 1}).
		Update(ctx, storage.BucketAttrsToUpdate{VersioningEnabled: true})

	var gerr *googleapi.Error
	if !errors.As(err, &gerr) || gerr.Code != http.StatusPreconditionFailed {
		t.Fatalf("stale ifMetagenerationMatch update: got %v, want googleapi.Error 412", err)
	}

	a2, err := bkt.Attrs(ctx)
	if err != nil {
		t.Fatalf("Attrs after rejected update: %v", err)
	}

	if a2.VersioningEnabled {
		t.Errorf("versioning enabled despite a rejected precondition")
	}

	// The correct metageneration must be accepted.
	if _, err := bkt.If(storage.BucketConditions{MetagenerationMatch: a.MetaGeneration}).
		Update(ctx, storage.BucketAttrsToUpdate{VersioningEnabled: true}); err != nil {
		t.Fatalf("update with correct ifMetagenerationMatch: %v", err)
	}

	a3, err := bkt.Attrs(ctx)
	if err != nil {
		t.Fatalf("Attrs after accepted update: %v", err)
	}

	if !a3.VersioningEnabled {
		t.Errorf("versioning not enabled after a correctly preconditioned update")
	}
}

// TestBucketLabelValidation checks that insert, patch and update reject labels
// GCS rejects, and leave no partial state behind.
func TestBucketLabelValidation(t *testing.T) {
	g := newRawGCS(t)
	g.createBucket("labels")

	const path = "/storage/v1/b/labels"

	long := strings.Repeat("a", 64)

	invalid := map[string]string{
		"uppercase key":    `{"UPPER":"x"}`,
		"leading digit":    `{"1bad":"x"}`,
		"leading dash":     `{"-bad":"x"}`,
		"empty key":        `{"":"x"}`,
		"space in key":     `{"a b":"x"}`,
		"long key":         `{"` + long + `":"x"}`,
		"uppercase value":  `{"ok":"BAD"}`,
		"space in value":   `{"ok":"a b"}`,
		"long value":       `{"ok":"` + long + `"}`,
		"one bad of these": `{"ok":"x","Bad":"x"}`,
	}

	for name, labels := range invalid {
		t.Run(name, func(t *testing.T) {
			body := `{"name":"labels-new","labels":` + labels + `}`

			for _, req := range []struct{ method, path string }{
				{http.MethodPatch, path}, {http.MethodPut, path}, {http.MethodPost, "/storage/v1/b?project=p"},
			} {
				status, _, resp := g.do(req.method, req.path, body)
				if status != http.StatusBadRequest || !strings.Contains(resp, `"reason":"invalid"`) {
					t.Errorf("%s %s: got %d %s, want 400 invalid", req.method, req.path, status, resp)
				}
			}

			if status, _, _ := g.do(http.MethodGet, "/storage/v1/b/labels-new", ""); status != http.StatusNotFound {
				t.Errorf("rejected insert left the bucket behind: %d", status)
			}
		})
	}

	if _, _, resp := g.do(http.MethodGet, path, ""); strings.Contains(resp, `"labels":{`) {
		t.Errorf("rejected labels were stored: %s", resp)
	}

	valid := `{"labels":{"a":"","equipe_1-x":"1-a_b","équipe":"été","` + long[1:] + `":"` + long[1:] + `"}}`
	if status, _, resp := g.do(http.MethodPatch, path, valid); status != http.StatusOK {
		t.Errorf("valid labels: got %d %s", status, resp)
	}
}

// TestBucketLabelsNullPatch checks that a patch with labels set to null, which
// is what gcloud --clear-labels sends, removes every label.
func TestBucketLabelsNullPatch(t *testing.T) {
	g := newRawGCS(t)
	g.createBucket("labels-null")

	const path = "/storage/v1/b/labels-null"

	for _, step := range []struct{ name, body, want string }{
		{"set", `{"labels":{"env":"prod","team":"a"}}`, `"labels":{"env":"prod","team":"a"}`},
		{"patch without labels keeps them", `{"versioning":{"enabled":true}}`, `"labels":{"env":"prod","team":"a"}`},
		{"empty object keeps them", `{"labels":{}}`, `"labels":{"env":"prod","team":"a"}`},
		{"null label removes one", `{"labels":{"team":null}}`, `"labels":{"env":"prod"}`},
		{"null labels removes all", `{"labels":null}`, ""},
	} {
		if status, _, resp := g.do(http.MethodPatch, path, step.body); status != http.StatusOK {
			t.Fatalf("%s: got %d %s", step.name, status, resp)
		}

		_, _, resp := g.do(http.MethodGet, path, "")
		if step.want == "" && strings.Contains(resp, `"labels"`) || !strings.Contains(resp, step.want) {
			t.Errorf("%s: bucket = %s, want labels %q", step.name, resp, step.want)
		}
	}
}

// TestBucketMalformedMetagenerationCondition checks that a bucket request with
// a metageneration condition that is not an integer is rejected, not served as
// if it had no condition.
func TestBucketMalformedMetagenerationCondition(t *testing.T) {
	g := newRawGCS(t)
	g.createBucket("bad-cond")

	const path = "/storage/v1/b/bad-cond"

	for _, param := range []string{"ifMetagenerationMatch", "ifMetagenerationNotMatch"} {
		for _, method := range []string{http.MethodGet, http.MethodPatch, http.MethodPut, http.MethodDelete} {
			status, _, resp := g.do(method, path+"?"+param+"=notanumber", `{"labels":{"a":"b"}}`)
			if status != http.StatusBadRequest || !strings.Contains(resp, `"reason":"invalidParameter"`) ||
				!strings.Contains(resp, param) || !strings.Contains(resp, "'notanumber'") {
				t.Errorf("%s %s: got %d %s, want 400 invalidParameter naming the parameter and value", method, param, status, resp)
			}
		}
	}

	if status, _, resp := g.do(http.MethodGet, path, ""); status != http.StatusOK || strings.Contains(resp, `"labels"`) {
		t.Fatalf("a rejected request changed the bucket: %d %s", status, resp)
	}

	if status, _, resp := g.do(http.MethodDelete, path+"?ifMetagenerationMatch=1", ""); status != http.StatusNoContent {
		t.Errorf("delete with the current metageneration: got %d %s, want 204", status, resp)
	}
}

// TestBucketLocationType checks the locationType of each kind of location.
func TestBucketLocationType(t *testing.T) {
	ctx, client := newStorageClient(t)

	for location, want := range map[string]string{
		"ASIA1": "dual-region", "EUR4": "dual-region", "EUR5": "dual-region", "EUR7": "dual-region",
		"EUR8": "dual-region", "NAM4": "dual-region",
		"US": "multi-region", "EU": "multi-region", "ASIA": "multi-region",
		"US-EAST1": "region", "ASIA-NORTHEAST1": "region",
	} {
		bkt := client.Bucket("loctype-" + strings.ToLower(location))
		if err := bkt.Create(ctx, e2eProject, &storage.BucketAttrs{Location: location}); err != nil {
			t.Fatalf("create in %s: %v", location, err)
		}

		attrs, err := bkt.Attrs(ctx)
		if err != nil {
			t.Fatalf("attrs in %s: %v", location, err)
		}

		if attrs.Location != strings.ToUpper(location) || attrs.LocationType != want {
			t.Errorf("%s: got %s %s, want %s", location, attrs.Location, attrs.LocationType, want)
		}
	}
}

// TestBucketLocationAndStorageClassValidation checks that an unknown location or
// storage class is rejected and leaves no partial state behind.
func TestBucketLocationAndStorageClassValidation(t *testing.T) {
	g := newRawGCS(t)

	const (
		insert = "/storage/v1/b?project=p"
		path   = "/storage/v1/b/attrs"
	)

	for bad, fields := range map[string]string{
		"FAKE_CLASS": `"storageClass":"FAKE_CLASS"`,
		"MARS-1":     `"location":"MARS-1"`,
		"US-EAST9":   `"location":"US-EAST9"`,
	} {
		status, _, resp := g.do(http.MethodPost, insert, `{"name":"attrs",`+fields+`}`)
		if status != http.StatusBadRequest || !strings.Contains(resp, `"reason":"invalid"`) || !strings.Contains(resp, "'"+bad+"'") {
			t.Errorf("insert %s: got %d %s, want 400 invalid naming the value", bad, status, resp)
		}

		if status, _, _ = g.do(http.MethodGet, path, ""); status != http.StatusNotFound {
			t.Errorf("insert %s left the bucket behind: %d", bad, status)
		}
	}

	if status, _, resp := g.do(http.MethodPost, insert,
		`{"name":"attrs","location":"europe-west12","storageClass":"COLDLINE"}`); status != http.StatusOK {
		t.Fatalf("valid insert: %d %s", status, resp)
	}

	for _, method := range []string{http.MethodPatch, http.MethodPut} {
		status, _, resp := g.do(method, path, `{"storageClass":"FAKE_CLASS","labels":{"a":"b"}}`)
		if status != http.StatusBadRequest || !strings.Contains(resp, "'FAKE_CLASS'") {
			t.Errorf("%s: got %d %s, want 400 naming the class", method, status, resp)
		}
	}

	_, _, resp := g.do(http.MethodGet, path, "")
	if !strings.Contains(resp, `"storageClass":"COLDLINE"`) || !strings.Contains(resp, `"location":"EUROPE-WEST12"`) ||
		strings.Contains(resp, `"labels"`) {
		t.Errorf("a rejected update changed the bucket: %s", resp)
	}

	if status, _, resp := g.do(http.MethodPatch, path, `{"storageClass":"NEARLINE"}`); status != http.StatusOK ||
		!strings.Contains(resp, `"storageClass":"NEARLINE"`) {
		t.Errorf("valid class update: %d %s", status, resp)
	}
}

// TestStorageClassAnyCase checks that a storage class is accepted in any case,
// as in the lower case examples of Google's documentation, and reads back in
// upper case.
func TestStorageClassAnyCase(t *testing.T) {
	g := newRawGCS(t)

	const bucket = "/storage/v1/b/class-case"

	for _, req := range []struct{ name, method, path, body, want string }{
		{"insert", http.MethodPost, "/storage/v1/b?project=p", `{"name":"class-case","storageClass":"nearline"}`, "NEARLINE"},
		{"patch", http.MethodPatch, bucket, `{"storageClass":"coldline"}`, "COLDLINE"},
		{"object insert", http.MethodPost, "/upload" + bucket + "/o?uploadType=media&name=a", "x", "COLDLINE"},
		{"rewrite", http.MethodPost, bucket + "/o/a/rewriteTo/b/class-case/o/a", `{"storageClass":"nearline"}`, "NEARLINE"},
		{
			"compose", http.MethodPost, bucket + "/o/b/compose",
			`{"sourceObjects":[{"name":"a"}],"destination":{"storageClass":"Archive"}}`, "ARCHIVE",
		},
	} {
		status, _, resp := g.do(req.method, req.path, req.body)
		if status != http.StatusOK || !strings.Contains(resp, `"storageClass":"`+req.want+`"`) {
			t.Errorf("%s: got %d %s, want class %s", req.name, status, resp, req.want)
		}
	}
}

// TestBucketConditionOnMissingBucket checks that a conditional request on a
// bucket that does not exist answers 404, not 412.
func TestBucketConditionOnMissingBucket(t *testing.T) {
	g := newRawGCS(t)
	g.createBucket("cond-present")

	for _, method := range []string{http.MethodGet, http.MethodPatch, http.MethodPut, http.MethodDelete} {
		for _, query := range []string{"ifMetagenerationMatch=99", "ifMetagenerationMatch=1", "ifMetagenerationNotMatch=1"} {
			status, _, body := g.do(method, "/storage/v1/b/cond-missing?"+query, "{}")
			if status != http.StatusNotFound || !strings.Contains(body, `"reason":"notFound"`) ||
				!strings.Contains(body, "cond-missing") {
				t.Errorf("%s ?%s: got %d %s, want 404 notFound", method, query, status, body)
			}
		}
	}

	if status, _, body := g.do(http.MethodPatch, "/storage/v1/b/cond-present?ifMetagenerationMatch=99", "{}"); status !=
		http.StatusPreconditionFailed {
		t.Errorf("unmet condition on a present bucket: got %d %s, want 412", status, body)
	}

	if status, _, body := g.do(http.MethodPatch, "/storage/v1/b/cond-present?ifMetagenerationMatch=1", "{}"); status != http.StatusOK {
		t.Errorf("met condition on a present bucket: got %d %s, want 200", status, body)
	}
}
