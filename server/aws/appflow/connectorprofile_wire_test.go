package appflow

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/appflow/driver"
)

func TestConnectorProfileToWireOmitsCredentials(t *testing.T) {
	p := &driver.ConnectorProfile{
		ConnectorProfileName: "sf",
		ConnectorType:        "Salesforce",
		Extra: map[string]json.RawMessage{
			"connectorProfileConfig": json.RawMessage(`{` +
				`"connectorProfileProperties":{"Salesforce":{"instanceUrl":"https://example.my.salesforce.com"}},` +
				`"connectorProfileCredentials":{"Salesforce":{"accessToken":"secret-tok"}}}`),
		},
	}

	out := connectorProfileToWire(p)

	body, err := json.Marshal(out)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	if strings.Contains(string(body), "secret-tok") {
		t.Fatalf("credentials echoed in describe output: %s", body)
	}

	if _, ok := out["connectorProfileProperties"]; !ok {
		t.Fatalf("connectorProfileProperties missing from describe output: %s", body)
	}
}
