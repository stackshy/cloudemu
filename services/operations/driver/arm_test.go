package driver_test

import (
	"testing"

	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

func TestARMStart(t *testing.T) {
	s := opdriver.ARMStart("/subscriptions/Sub/providers/Microsoft.Compute/locations/eastus/operationStatuses/Op",
		"Microsoft.Compute", "delete", "disk-1")

	if s.Name != "/subscriptions/sub/providers/microsoft.compute/locations/eastus/operationstatuses/op" || s.Parent != "sub" {
		t.Errorf("Name, Parent = %q, %q", s.Name, s.Parent)
	}

	if s.Service != "Microsoft.Compute" || s.Type != "delete" || s.Target != "disk-1" || s.ResultPath != "" {
		t.Errorf("start = %+v", s)
	}

	if s := opdriver.ARMStart("/providers/x", "x", "create", ""); s.Parent != "" {
		t.Errorf("Parent = %q, want none outside a subscription", s.Parent)
	}
}
