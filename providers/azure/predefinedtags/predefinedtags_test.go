package predefinedtags

import (
	"context"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
)

func TestCreateAndDeleteName(t *testing.T) {
	m := New()

	if _, created, err := m.CreateOrUpdateTagName(t.Context(), "s", "env"); err != nil || !created {
		t.Fatalf("CreateName = %v, %v, want created", created, err)
	}

	if n, created, err := m.CreateOrUpdateTagName(t.Context(), "s", "ENV"); err != nil || created || n.Name != "env" {
		t.Fatalf("second CreateName = %+v, %v, %v, want the existing name", n, created, err)
	}

	for _, bad := range []string{"", "microsoftThing", "Azure-x", "windowsy"} {
		if _, _, err := m.CreateOrUpdateTagName(t.Context(), "s", bad); !cerrors.IsInvalidArgument(err) {
			t.Errorf("CreateName(%q) err = %v, want InvalidArgument", bad, err)
		}
	}

	if _, err := m.DeleteTagName(t.Context(), "s", "env", true); !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("DeleteName in use err = %v, want FailedPrecondition", err)
	}

	if existed, err := m.DeleteTagName(t.Context(), "s", "env", false); err != nil || !existed {
		t.Fatalf("DeleteName = %v, %v", existed, err)
	}

	if existed, err := m.DeleteTagName(t.Context(), "s", "env", false); err != nil || existed {
		t.Fatalf("DeleteName of a missing name = %v, %v, want false nil", existed, err)
	}
}

func TestValues(t *testing.T) {
	m := New()

	if n, created, err := m.CreateOrUpdateTagValue(t.Context(), "s", "env", "prod"); err != nil || !created || len(n.Values) != 1 {
		t.Fatalf("CreateValue = %+v, %v, %v", n, created, err)
	}

	if _, created, _ := m.CreateOrUpdateTagValue(t.Context(), "s", "env", "prod"); created {
		t.Fatal("a repeated value is not new")
	}

	if _, err := m.DeleteTagName(t.Context(), "s", "env", false); !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("DeleteName with values err = %v, want FailedPrecondition", err)
	}

	if _, err := m.DeleteTagValue(t.Context(), "s", "env", "prod", true); !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("DeleteValue in use err = %v, want FailedPrecondition", err)
	}

	if existed, err := m.DeleteTagValue(t.Context(), "s", "env", "prod", false); err != nil || !existed {
		t.Fatalf("DeleteValue = %v, %v", existed, err)
	}

	if existed, _ := m.DeleteTagValue(t.Context(), "s", "env", "prod", false); existed {
		t.Fatal("deleting a missing value reports false")
	}

	long := make([]byte, maxValueLen+1)
	if _, _, err := m.CreateOrUpdateTagValue(t.Context(), "s", "env", string(long)); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("long value err = %v", err)
	}
}

func TestSnapshotRoundTrip(t *testing.T) {
	ctx := context.Background()
	m := New()
	_, _, _ = m.CreateOrUpdateTagValue(t.Context(), "s", "env", "prod")
	_, _, _ = m.CreateOrUpdateTagName(t.Context(), "other", "team")

	data, err := snapshottest.Take(ctx, m, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	r := New()
	if err := r.Restore(ctx, data); err != nil {
		t.Fatal(err)
	}

	got, err := r.ListTagNames(ctx, "s")
	if err != nil || len(got) != 1 || got[0].Name != "env" || len(got[0].Values) != 1 || got[0].Values[0] != "prod" {
		t.Fatalf("restored = %+v", got)
	}

	if other, _ := r.ListTagNames(ctx, "other"); len(other) != 1 {
		t.Fatal("names are per subscription")
	}
}
