package kubernetes_test

import (
	"slices"
	"testing"

	"k8s.io/client-go/discovery"
	"k8s.io/client-go/rest"
)

// TestDiscoveryCategories lists the resources of each category as `kubectl get
// <category>` does: "all" has the kinds a real cluster puts in it, and a custom
// resource is in the categories its definition names.
func TestDiscoveryCategories(t *testing.T) {
	base, done := newFixture(t)
	defer done()

	createWidgetCRD(t, base)

	dc, err := discovery.NewDiscoveryClientForConfig(&rest.Config{Host: base})
	if err != nil {
		t.Fatal(err)
	}

	_, lists, err := dc.ServerGroupsAndResources()
	if err != nil {
		t.Fatalf("read discovery: %v", err)
	}

	got := map[string][]string{}

	for _, list := range lists {
		for _, r := range list.APIResources {
			for _, category := range r.Categories {
				got[category] = append(got[category], list.GroupVersion+" "+r.Name)
			}
		}
	}

	want := map[string][]string{
		"all": {
			"apps/v1 daemonsets", "apps/v1 deployments", "apps/v1 replicasets", "apps/v1 statefulsets",
			"autoscaling/v2 horizontalpodautoscalers", "batch/v1 cronjobs", "batch/v1 jobs",
			"example.com/v1 widgets", "v1 pods", "v1 services",
		},
		"gadgets": {"example.com/v1 widgets"},
	}

	if len(got) != len(want) {
		t.Errorf("categories = %v, want %v", got, want)
	}

	for category, names := range want {
		slices.Sort(got[category])

		if !slices.Equal(got[category], names) {
			t.Errorf("category %s = %v, want %v", category, got[category], names)
		}
	}
}
