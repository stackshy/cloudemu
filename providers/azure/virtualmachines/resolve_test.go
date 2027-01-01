package virtualmachines

import (
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

var _ driver.InstanceResolver = (*Mock)(nil)

func TestResolveInstance(t *testing.T) {
	m := newTestMock()
	ctx := t.Context()

	launch := func(sub string) string {
		t.Helper()

		tags := map[string]string{armNameTag: "vm-1"}
		if sub != "" {
			tags[subTag] = sub
		}

		run, err := m.RunInstances(ctx, driver.InstanceConfig{ImageID: "img", ResourceGroup: "rg", Tags: tags}, 1)
		if err != nil {
			t.Fatal(err)
		}

		return run[0].ID
	}

	armID := func(sub string) string {
		return "/subscriptions/" + sub + "/resourceGroups/rg/providers/Microsoft.Compute/virtualMachines/vm-1"
	}

	own, other := launch(""), launch("sub-b")

	for ref, want := range map[string]string{
		own:                                      own,
		armID(m.opts.AccountID):                  own,
		strings.ToUpper(armID(m.opts.AccountID)): own,
		armID("sub-b"):                           other,
	} {
		if got, err := m.ResolveInstance(ctx, ref); err != nil || got != want {
			t.Errorf("ResolveInstance(%q) = %q, %v, want %q", ref, got, err, want)
		}
	}

	if err := m.TerminateInstances(ctx, []string{other}); err != nil {
		t.Fatal(err)
	}

	for _, ref := range []string{"", "vm-1", armID("sub-b"), armID("sub-c")} {
		if _, err := m.ResolveInstance(ctx, ref); !cerrors.IsNotFound(err) {
			t.Errorf("ResolveInstance(%q) err = %v, want NotFound", ref, err)
		}
	}
}
