package managementlocks

import (
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

func TestCanonicalLevel(t *testing.T) {
	ok := map[string]string{"cannotdelete": LevelCanNotDelete, "CanNotDelete": LevelCanNotDelete, "READONLY": LevelReadOnly}
	for in, want := range ok {
		if got, err := CanonicalLevel(in); err != nil || got != want {
			t.Errorf("CanonicalLevel(%q) = %q, %v, want %q", in, got, err, want)
		}
	}

	for _, in := range []string{"", "NotSpecified", "Nope"} {
		if _, err := CanonicalLevel(in); !cerrors.IsInvalidArgument(err) {
			t.Errorf("CanonicalLevel(%q) err = %v, want InvalidArgument", in, err)
		}
	}
}

func TestValidateLock(t *testing.T) {
	if err := ValidateLock("lock-1", "notes"); err != nil {
		t.Fatal(err)
	}

	bad := []struct{ name, notes string }{
		{"", ""},
		{"a/b", ""},
		{"a?b", ""},
		{strings.Repeat("x", maxNameLen+1), ""},
		{"ok", strings.Repeat("n", maxNotesLen+1)},
	}
	for _, c := range bad {
		if err := ValidateLock(c.name, c.notes); !cerrors.IsInvalidArgument(err) {
			t.Errorf("ValidateLock(%.20q) err = %v, want InvalidArgument", c.name, err)
		}
	}
}

func TestAtScopeIncludesAncestors(t *testing.T) {
	m := New()
	m.Put("/subscriptions/s", "sub", LevelReadOnly, "")
	m.Put("/subscriptions/s/resourceGroups/rg", "rg", LevelCanNotDelete, "")
	m.Put("/subscriptions/s/resourceGroups/rg/providers/A.B/c/d", "child", LevelCanNotDelete, "")
	m.Put("/subscriptions/s10", "other", LevelCanNotDelete, "")

	got := m.AtScope("/subscriptions/s/resourceGroups/rg")
	if len(got) != 2 || got[0].Name != "sub" || got[1].Name != "rg" {
		t.Fatalf("AtScope = %+v, want [sub rg]", got)
	}
}
