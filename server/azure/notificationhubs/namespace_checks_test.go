package notificationhubs

import "testing"

// Namespace name, location and SKU are checked.
func TestNamespaceRefusal(t *testing.T) {
	good := &putBody{Location: "eastus", SKU: &sku{Name: "Standard"}}
	if msg := namespaceRefusal("hubns1", good); msg != "" {
		t.Errorf("good: %s", msg)
	}

	cases := []struct {
		name string
		body *putBody
	}{
		{"a", &putBody{Location: "eastus", SKU: &sku{Name: "Gold"}}},
		{"1hubns", good},
		{"hubns-", good},
		{"hub_ns", good},
		{"hubns1", &putBody{SKU: &sku{Name: "Free"}}},
		{"hubns1", &putBody{Location: "eastus"}},
		{"hubns1", &putBody{Location: "eastus", SKU: &sku{Name: "Gold"}}},
	}
	for i, c := range cases {
		if msg := namespaceRefusal(c.name, c.body); msg == "" {
			t.Errorf("case %d accepted", i)
		}
	}
}
