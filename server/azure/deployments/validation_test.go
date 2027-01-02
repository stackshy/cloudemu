package deployments

import (
	"strings"
	"testing"

	template "github.com/stackshy/cloudemu/v2/internal/armtemplate"
	"github.com/stackshy/cloudemu/v2/providers/azure/armdeployments"
	rpdriver "github.com/stackshy/cloudemu/v2/services/rpregistration/driver"
)

type fakeCatalog struct{}

func (fakeCatalog) GetProvider(ns string) (*rpdriver.Provider, bool) {
	if ns == "Microsoft.Storage" {
		return &rpdriver.Provider{Namespace: ns}, true
	}

	return nil, false
}

// Bad deployment names and unknown resource types are refused.
func TestCheckDeploymentNameAndKnownTypes(t *testing.T) {
	h := &Handler{store: armdeployments.New(), catalog: fakeCatalog{}}

	for _, name := range []string{"bad name!", strings.Repeat("a", 65), ""} {
		if err := h.checkDeploymentName(&route{name: name}); err == nil {
			t.Errorf("name %q accepted", name)
		}
	}

	if err := h.checkDeploymentName(&route{name: "good-name_1.0(x)"}); err != nil {
		t.Errorf("good name: %v", err)
	}

	bogus := []*template.Resource{{Type: "Microsoft.Bogus/x"}}
	if err := h.checkKnownTypes(bogus); err == nil {
		t.Error("unknown type accepted")
	}

	known := []*template.Resource{{Type: "Microsoft.Storage/storageAccounts"}}
	if err := h.checkKnownTypes(known); err != nil {
		t.Errorf("known type: %v", err)
	}
}
