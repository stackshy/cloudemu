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

func TestConnectorProfileToWireOmitsCreateOnlyFields(t *testing.T) {
	p := &driver.ConnectorProfile{
		ConnectorProfileName: "sf",
		Extra: map[string]json.RawMessage{
			"clientToken": json.RawMessage(`"tok-123"`),
			"kmsArn":      json.RawMessage(`"arn:aws:kms:us-east-1:111111111111:key/abc"`),
		},
	}

	out := connectorProfileToWire(p)

	for _, k := range []string{"clientToken", "kmsArn", "connectorProfileConfig"} {
		if _, ok := out[k]; ok {
			t.Fatalf("create-only field %q echoed in describe output: %v", k, out)
		}
	}
}
