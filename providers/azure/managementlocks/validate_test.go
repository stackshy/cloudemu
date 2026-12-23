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
	for _, l := range []Lock{
		{Scope: "/subscriptions/s", Name: "sub", Level: LevelReadOnly},
		{Scope: "/subscriptions/s/resourceGroups/rg", Name: "rg", Level: LevelCanNotDelete},
		{Scope: "/subscriptions/s/resourceGroups/rg/providers/A.B/c/d", Name: "child", Level: LevelCanNotDelete},
		{Scope: "/subscriptions/s10", Name: "other", Level: LevelCanNotDelete},
	} {
		if _, _, err := m.Put(l.Scope, l.Name, l.Level, ""); err != nil {
			t.Fatal(err)
		}
	}

	got := m.AtScope("/subscriptions/s/resourceGroups/rg")
	if len(got) != 2 || got[0].Name != "sub" || got[1].Name != "rg" {
		t.Fatalf("AtScope = %+v, want [sub rg]", got)
	}
}

func TestPutRejectsInvalidLocks(t *testing.T) {
	m := New()

	if _, _, err := m.Put("/subscriptions/s", "l", "NotSpecified", ""); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("Put with NotSpecified err = %v, want InvalidArgument", err)
	}

	if _, _, err := m.Put("/subscriptions/s", "a/b", LevelReadOnly, ""); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("Put with a bad name err = %v, want InvalidArgument", err)
	}

	if _, ok := m.Get("/subscriptions/s", "l"); ok {
		t.Fatal("a refused lock was stored")
	}

	l, _, err := m.Put("/subscriptions/s", "l", "readonly", "")
	if err != nil || l.Level != LevelReadOnly {
		t.Fatalf("Put = %+v, %v, want the enum casing", l, err)
	}
}
