package catalog

import (
	"strings"
	"testing"
)

func TestCatalog(t *testing.T) {
	last := ""

	for i := range Len() {
		a := At(i)
		if a.Name <= last || a.Title == "" || !strings.HasSuffix(a.Name, ".googleapis.com") {
			t.Errorf("bad entry %+v after %q", a, last)
		}

		if got, ok := Find(a.Name); !ok || got != i {
			t.Errorf("Find(%s) = %d, %v; want %d", a.Name, got, ok, i)
		}

		last = a.Name
	}

	for _, name := range []string{"", "nope.googleapis.com", "zzz"} {
		if i, ok := Find(name); ok {
			t.Errorf("Find(%q) = %d, want none", name, i)
		}
	}
}
