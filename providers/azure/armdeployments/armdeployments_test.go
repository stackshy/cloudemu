package armdeployments

import (
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/armdeployments/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

func put(t *testing.T, m *Mock, d *driver.Deployment) (existed bool) {
	t.Helper()

	existed, err := m.CreateOrUpdateDeployment(t.Context(), d)
	if err != nil {
		t.Fatal(err)
	}

	return existed
}

func list(t *testing.T, m *Mock, sub, rg string) []driver.Deployment {
	t.Helper()

	got, err := m.ListDeployments(t.Context(), sub, rg)
	if err != nil {
		t.Fatal(err)
	}

	return got
}

func TestSubscriptionAndGroupRecordsDoNotMix(t *testing.T) {
	m := New()
	put(t, m, &driver.Deployment{Subscription: "s", ResourceGroup: "", Name: "d", Location: "eastus"})
	put(t, m, &driver.Deployment{Subscription: "s", ResourceGroup: "rg", Name: "d"})

	if got := list(t, m, "s", ""); len(got) != 1 || got[0].Location != "eastus" {
		t.Errorf("subscription list = %+v", got)
	}

	if got := list(t, m, "s", "rg"); len(got) != 1 || got[0].Location != "" {
		t.Errorf("group list = %+v", got)
	}

	if existed, err := m.DeleteDeployment(t.Context(), "s", "", "d"); err != nil || !existed {
		t.Fatalf("subscription delete = %v, %v", existed, err)
	}

	if _, err := m.GetDeployment(t.Context(), "s", "rg", "d"); err != nil {
		t.Errorf("deleting the subscription deployment removed the group one: %v", err)
	}

	if _, err := m.GetDeployment(t.Context(), "s", "", "d"); !cerrors.IsNotFound(err) {
		t.Errorf("deleted deployment err = %v, want NotFound", err)
	}
}

// TestStoredDeploymentIsACopy: neither the caller's record nor a returned one
// shares maps or slices with the store.
func TestStoredDeploymentIsACopy(t *testing.T) {
	m := New()
	d := &driver.Deployment{
		Subscription: "s", ResourceGroup: "rg", Name: "d", Tags: map[string]string{"k": "v"},
		Outputs:         map[string]driver.Output{"o": {Value: map[string]any{"k": "v"}}},
		OutputResources: []string{"id"},
	}
	put(t, m, d)

	change := func(d *driver.Deployment) {
		d.Tags["k"] = "changed"
		d.Outputs["o"].Value.(map[string]any)["k"] = "changed"
		d.OutputResources[0] = "changed"
	}
	change(d)

	got, err := m.GetDeployment(t.Context(), "S", "RG", "D")
	if err != nil {
		t.Fatal(err)
	}

	change(got)
	change(&list(t, m, "s", "rg")[0])

	again, ok := m.Recorded("s", "rg", "d")
	if !ok || again.Tags["k"] != "v" || again.OutputResources[0] != "id" || again.Outputs["o"].Value.(map[string]any)["k"] != "v" {
		t.Fatalf("stored deployment changed: %+v", again)
	}
}

// TestPurgeResourceGroup removes a group's deployments and no others.
func TestPurgeResourceGroup(t *testing.T) {
	m := New()
	for _, rg := range []string{"", "rg", "rg2"} {
		put(t, m, &driver.Deployment{Subscription: "s", ResourceGroup: rg, Name: "d"})
	}

	if err := m.Purge(t.Context(), scope.Scope{Subscription: "S", ResourceGroup: "RG"}); err != nil {
		t.Fatal(err)
	}

	if len(list(t, m, "s", "rg")) != 0 || len(list(t, m, "s", "rg2")) != 1 || len(list(t, m, "s", "")) != 1 {
		t.Fatal("the purge removed the wrong deployments")
	}
}
