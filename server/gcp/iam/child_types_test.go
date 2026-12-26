package iam

import (
	"strings"
	"testing"

	rolecatalog "github.com/stackshy/cloudemu/v2/providers/gcp/iam/catalog"
)

// TestChildTypesAreInTheCatalog finds a misspelled type, which no permission
// would ever match.
func TestChildTypesAreInTheCatalog(t *testing.T) {
	for parent, children := range childTypes() {
		service, _, _ := strings.Cut(parent, ".")
		names := []string{parent}

		if children != allChildTypes {
			for _, child := range strings.Fields(children) {
				names = append(names, service+"."+child)
			}
		}

		for _, name := range names {
			if !rolecatalog.HasResource(name) {
				t.Errorf("%s: the catalog has no permissions for %s", parent, name)
			}
		}
	}
}
