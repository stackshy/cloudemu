// Package gcp_test: suite cell STORAGE / gcp / sdk-compat lifecycle conditions.
//
// Drives the real cloud.google.com/go/storage SDK against the emulator to
// prove the full GCS lifecycle rule condition set (numNewerVersions, isLive,
// createdBefore, matchesStorageClass, matchesPrefix/Suffix, age) round-trips
// through Create/Update -> Attrs, rather than collapsing to age-only.
package gcs_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"cloud.google.com/go/storage"
)

// TestLifecycleConditionsRoundTrip sets a lifecycle whose rules exercise the
// versioning-aware and date/class conditions, then reads them back and asserts
// every condition survives.
func TestLifecycleConditionsRoundTrip(t *testing.T) {
	ctx, client := newStorageClient(t)

	created := time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC)

	attrs := &storage.BucketAttrs{
		VersioningEnabled: true,
		Lifecycle: storage.Lifecycle{Rules: []storage.LifecycleRule{
			{
				Action: storage.LifecycleAction{Type: storage.DeleteAction},
				Condition: storage.LifecycleCondition{
					NumNewerVersions: 3,
					Liveness:         storage.Archived,
					CreatedBefore:    created,
				},
			},
			{
				Action: storage.LifecycleAction{Type: storage.SetStorageClassAction, StorageClass: "COLDLINE"},
				Condition: storage.LifecycleCondition{
					AgeInDays:             60,
					Liveness:              storage.Live,
					MatchesStorageClasses: []string{"STANDARD", "NEARLINE"},
					MatchesPrefix:         []string{"logs/"},
					MatchesSuffix:         []string{".log"},
				},
			},
		}},
	}

	b := client.Bucket("e2e-lc-conditions")
	if err := b.Create(ctx, e2eProject, attrs); err != nil {
		t.Fatalf("Create bucket with lifecycle: %v", err)
	}

	got, err := b.Attrs(ctx)
	if err != nil {
		t.Fatalf("bucket Attrs: %v", err)
	}

	if len(got.Lifecycle.Rules) != 2 {
		t.Fatalf("lifecycle rules = %d, want 2 (conditions dropped?): %+v", len(got.Lifecycle.Rules), got.Lifecycle.Rules)
	}

	r0 := got.Lifecycle.Rules[0]
	if r0.Action.Type != storage.DeleteAction {
		t.Errorf("rule0 action = %q, want Delete", r0.Action.Type)
	}

	if r0.Condition.NumNewerVersions != 3 {
		t.Errorf("rule0 NumNewerVersions = %d, want 3", r0.Condition.NumNewerVersions)
	}

	if r0.Condition.Liveness != storage.Archived {
		t.Errorf("rule0 Liveness = %v, want Archived (isLive:false)", r0.Condition.Liveness)
	}

	if !r0.Condition.CreatedBefore.Equal(created) {
		t.Errorf("rule0 CreatedBefore = %v, want %v", r0.Condition.CreatedBefore, created)
	}

	r1 := got.Lifecycle.Rules[1]
	if r1.Action.Type != storage.SetStorageClassAction || r1.Action.StorageClass != "COLDLINE" {
		t.Errorf("rule1 action = %+v, want SetStorageClass COLDLINE", r1.Action)
	}

	if r1.Condition.AgeInDays != 60 {
		t.Errorf("rule1 AgeInDays = %d, want 60", r1.Condition.AgeInDays)
	}

	if r1.Condition.Liveness != storage.Live {
		t.Errorf("rule1 Liveness = %v, want Live (isLive:true)", r1.Condition.Liveness)
	}

	if !equalStrings(r1.Condition.MatchesStorageClasses, []string{"STANDARD", "NEARLINE"}) {
		t.Errorf("rule1 MatchesStorageClasses = %v, want [STANDARD NEARLINE]", r1.Condition.MatchesStorageClasses)
	}

	if !equalStrings(r1.Condition.MatchesPrefix, []string{"logs/"}) {
		t.Errorf("rule1 MatchesPrefix = %v, want [logs/]", r1.Condition.MatchesPrefix)
	}

	if !equalStrings(r1.Condition.MatchesSuffix, []string{".log"}) {
		t.Errorf("rule1 MatchesSuffix = %v, want [.log]", r1.Condition.MatchesSuffix)
	}
}

// TestLifecycleConditionsUpdate confirms conditions also survive the PATCH
// (Bucket.Update) path, not just Create.
func TestLifecycleConditionsUpdate(t *testing.T) {
	ctx, client := newStorageClient(t)
	b := mustCreateBucket(t, ctx, client, "e2e-lc-update")

	lc := storage.Lifecycle{Rules: []storage.LifecycleRule{{
		Action: storage.LifecycleAction{Type: storage.DeleteAction},
		Condition: storage.LifecycleCondition{
			NumNewerVersions: 5,
			MatchesPrefix:    []string{"tmp/"},
		},
	}}}

	if _, err := b.Update(ctx, storage.BucketAttrsToUpdate{Lifecycle: &lc}); err != nil {
		t.Fatalf("bucket Update(Lifecycle): %v", err)
	}

	got, err := b.Attrs(ctx)
	if err != nil {
		t.Fatalf("Attrs after update: %v", err)
	}

	if len(got.Lifecycle.Rules) != 1 {
		t.Fatalf("lifecycle rules = %d, want 1", len(got.Lifecycle.Rules))
	}

	if got.Lifecycle.Rules[0].Condition.NumNewerVersions != 5 {
		t.Errorf("NumNewerVersions = %d, want 5 (dropped on PATCH?)", got.Lifecycle.Rules[0].Condition.NumNewerVersions)
	}

	if !equalStrings(got.Lifecycle.Rules[0].Condition.MatchesPrefix, []string{"tmp/"}) {
		t.Errorf("MatchesPrefix = %v, want [tmp/]", got.Lifecycle.Rules[0].Condition.MatchesPrefix)
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}

	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}

	return true
}

// TestLifecycleInvalidRulesRejected sends rules Google refuses. Each is a 400
// naming the bad field, and the configuration set before stays in place.
func TestLifecycleInvalidRulesRejected(t *testing.T) {
	const (
		valid  = `{"lifecycle":{"rule":[{"action":{"type":"Delete"},"condition":{"age":30}}]}}`
		stored = `"lifecycle":{"rule":[{"action":{"type":"Delete"},"condition":{"age":30}}]}`
	)

	g := newRawGCS(t)
	g.createBucket("lc-invalid")

	if status, _, body := g.do(http.MethodPatch, "/storage/v1/b/lc-invalid", valid); status != http.StatusOK {
		t.Fatalf("valid lifecycle: %d %s", status, body)
	}

	for name, tc := range map[string]struct{ rule, want string }{
		"unknown action":    {`{"action":{"type":"BogusAction"},"condition":{"age":1}}`, "BogusAction"},
		"unknown condition": {`{"action":{"type":"Delete"},"condition":{"bogusCond":1}}`, "bogusCond"},
		"empty condition":   {`{"action":{"type":"Delete"},"condition":{}}`, "at least one condition"},
		"negative age":      {`{"action":{"type":"Delete"},"condition":{"age":-5}}`, "-5"},
	} {
		t.Run(name, func(t *testing.T) {
			lifecycle := `"lifecycle":{"rule":[` + tc.rule + `]}`

			for _, method := range []string{http.MethodPatch, http.MethodPut} {
				status, _, body := g.do(method, "/storage/v1/b/lc-invalid", `{"labels":{"half":"applied"},`+lifecycle+`}`)
				if status != http.StatusBadRequest || !strings.Contains(body, tc.want) {
					t.Errorf("%s: %d %s, want 400 naming %q", method, status, body, tc.want)
				}
			}

			_, _, body := g.do(http.MethodGet, "/storage/v1/b/lc-invalid", "")
			if !strings.Contains(body, stored) || strings.Contains(body, "half") {
				t.Errorf("a refused update changed the bucket: %s", body)
			}

			status, _, body := g.do(http.MethodPost, "/storage/v1/b?project=p", `{"name":"lc-new",`+lifecycle+`}`)
			if status != http.StatusBadRequest {
				t.Errorf("insert: %d %s, want 400", status, body)
			}

			if status, _, _ = g.do(http.MethodGet, "/storage/v1/b/lc-new", ""); status != http.StatusNotFound {
				t.Errorf("a refused insert left the bucket behind: %d", status)
			}
		})
	}
}

// TestLifecycleSizeConditions sends the size conditions in both JSON forms of an
// int64. They are answered as strings, the form the Go client decodes.
func TestLifecycleSizeConditions(t *testing.T) {
	g := newRawGCS(t)
	g.createBucket("lc-size")

	status, _, body := g.do(http.MethodPatch, "/storage/v1/b/lc-size",
		`{"lifecycle":{"rule":[{"action":{"type":"Delete"},"condition":{"sizeAboveBytes":1024,"sizeBelowBytes":"4096"}}]}}`)
	if status != http.StatusOK || !strings.Contains(body, `"condition":{"sizeAboveBytes":"1024","sizeBelowBytes":"4096"}`) {
		t.Errorf("size conditions: %d %s", status, body)
	}
}

// TestLifecycleCleared covers the ways to remove a lifecycle configuration.
func TestLifecycleCleared(t *testing.T) {
	g := newRawGCS(t)
	g.createBucket("lc-clear")

	for _, tc := range [][2]string{
		{http.MethodPatch, `{"lifecycle":{"rule":[]}}`},
		{http.MethodPatch, `{"lifecycle":{}}`},
		{http.MethodPatch, `{"lifecycle":null}`},
		{http.MethodPut, `{}`},
	} {
		if _, _, body := g.do(http.MethodPatch, "/storage/v1/b/lc-clear",
			`{"lifecycle":{"rule":[{"action":{"type":"Delete"},"condition":{"age":1}}]}}`); !strings.Contains(body, `"age":1`) {
			t.Fatalf("set lifecycle: %s", body)
		}

		status, _, body := g.do(tc[0], "/storage/v1/b/lc-clear", tc[1])
		if status != http.StatusOK || strings.Contains(body, "lifecycle") {
			t.Errorf("%s %s: %d %s, want no lifecycle", tc[0], tc[1], status, body)
		}
	}
}
