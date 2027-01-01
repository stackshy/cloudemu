package monitor

import "testing"

func TestResourceLocationDefault(t *testing.T) {
	m, _ := newTestMock()

	if m.ResourceLocation("") != "eastus" || m.ResourceLocation("westus") != "westus" {
		t.Error("ResourceLocation does not default to eastus")
	}
}
