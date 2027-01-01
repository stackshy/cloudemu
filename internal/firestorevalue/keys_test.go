package firestorevalue

import "testing"

func TestPathKeys(t *testing.T) {
	if got, want := ProjectPrefix("project"), "project\x00"; got != want {
		t.Fatalf("ProjectPrefix = %q, want %q", got, want)
	}
	if got, want := DatabaseKey("project", "database"), "project\x00database"; got != want {
		t.Fatalf("DatabaseKey = %q, want %q", got, want)
	}
	if got, want := NamespacePrefix("project", "database"), "project\x00database\x00"; got != want {
		t.Fatalf("NamespacePrefix = %q, want %q", got, want)
	}
	if got, want := CollectionKey("project", "database", "collection/doc"), "project\x00database\x00collection/doc"; got != want {
		t.Fatalf("CollectionKey = %q, want %q", got, want)
	}
}
