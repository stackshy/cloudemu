package archguard

import (
	"slices"
	"strconv"
	"strings"
	"testing"
)

const ipallocPath = "github.com/stackshy/cloudemu/v2/internal/ipalloc"

// TestGuardNoIPAllocInHandlers keeps subnet IP allocation in the providers:
// no non-test file under server/ imports internal/ipalloc, so a handler never
// picks an IP from a subnet range itself.
func TestGuardNoIPAllocInHandlers(t *testing.T) {
	s := repo(t)

	var found []string

	for _, rel := range prodFiles(s.files, []string{"server/"}) {
		f, err := s.parse(rel)
		if err != nil {
			t.Fatal(err)
		}

		for _, imp := range f.Imports {
			if p, err := strconv.Unquote(imp.Path.Value); err == nil && p == ipallocPath {
				found = append(found, rel)
			}
		}
	}

	slices.Sort(found)

	if len(found) > 0 {
		t.Errorf("subnet IPs are leased by the provider (driver.SubnetIPs); these handlers import ipalloc:\n%s",
			strings.Join(found, "\n"))
	}
}
