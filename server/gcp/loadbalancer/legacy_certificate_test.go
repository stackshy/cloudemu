package loadbalancer

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	lbdriver "github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
)

// An older snapshot can hold a private key inside selfManaged.
func TestLegacyCertificateKeyNotReturned(t *testing.T) {
	res := &lbdriver.GCPResource{
		Collection: resourceSslCertificates, Name: "c",
		Body: map[string]any{"privateKey": "a", "selfManaged": map[string]any{"certificate": "x", "privateKey": "b"}},
	}

	out := gcpResourceJSON(res, gcprest.ResourcePath{Project: "p", Scope: gcprest.ScopeGlobal}, "http://h")

	self, _ := out["selfManaged"].(map[string]any)
	if out["privateKey"] != nil || self["privateKey"] != nil || self["certificate"] != "x" {
		t.Errorf("response = %v", out)
	}
}
