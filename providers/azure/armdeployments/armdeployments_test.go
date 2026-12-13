package armdeployments

import "testing"

func TestSubscriptionAndGroupRecordsDoNotMix(t *testing.T) {
	m := New()
	m.Put(&Deployment{Subscription: "s", ResourceGroup: "", Name: "d", Location: "eastus"})
	m.Put(&Deployment{Subscription: "s", ResourceGroup: "rg", Name: "d"})

	if got := m.List("s", ""); len(got) != 1 || got[0].Location != "eastus" {
		t.Errorf("subscription list = %+v", got)
	}

	if got := m.List("s", "rg"); len(got) != 1 || got[0].Location != "" {
		t.Errorf("group list = %+v", got)
	}

	if !m.Delete("s", "", "d") {
		t.Fatal("subscription delete failed")
	}

	if _, ok := m.Get("s", "rg", "d"); !ok {
		t.Error("deleting the subscription deployment removed the group one")
	}
}
