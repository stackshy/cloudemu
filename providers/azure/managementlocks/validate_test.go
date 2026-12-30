package managementlocks

import (
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/managementlocks/driver"
)

func TestCanonicalLevel(t *testing.T) {
	ok := map[string]string{"cannotdelete": driver.LevelCanNotDelete, "CanNotDelete": driver.LevelCanNotDelete, "READONLY": driver.LevelReadOnly}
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
	for _, l := range []driver.Lock{
		{Scope: "/subscriptions/s", Name: "sub", Level: driver.LevelReadOnly},
		{Scope: "/subscriptions/s/resourceGroups/rg", Name: "rg", Level: driver.LevelCanNotDelete},
		{Scope: "/subscriptions/s/resourceGroups/rg/providers/A.B/c/d", Name: "child", Level: driver.LevelCanNotDelete},
		{Scope: "/subscriptions/s10", Name: "other", Level: driver.LevelCanNotDelete},
	} {
		put(t, m, l.Scope, l.Name, l.Level)
	}

	got, err := m.ListLocksAtScope(t.Context(), "/subscriptions/s/resourceGroups/rg")
	if err != nil || len(got) != 2 || got[0].Name != "sub" || got[1].Name != "rg" {
		t.Fatalf("AtScope = %+v, want [sub rg]", got)
	}
}

func TestCreateOrUpdateLockRejectsInvalidLocks(t *testing.T) {
	m := New()

	if _, _, err := m.CreateOrUpdateLock(t.Context(), driver.Lock{Scope: "/subscriptions/s", Name: "l", Level: "NotSpecified"}); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("Put with NotSpecified err = %v, want InvalidArgument", err)
	}

	if _, _, err := m.CreateOrUpdateLock(t.Context(), driver.Lock{Scope: "/subscriptions/s", Name: "a/b", Level: driver.LevelReadOnly}); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("Put with a bad name err = %v, want InvalidArgument", err)
	}

	if _, err := m.GetLock(t.Context(), "/subscriptions/s", "l"); !cerrors.IsNotFound(err) {
		t.Fatal("a refused lock was stored")
	}

	l, _, err := m.CreateOrUpdateLock(t.Context(), driver.Lock{Scope: "/subscriptions/s", Name: "l", Level: "readonly"})
	if err != nil || l.Level != driver.LevelReadOnly {
		t.Fatalf("Put = %+v, %v, want the enum casing", l, err)
	}
}
