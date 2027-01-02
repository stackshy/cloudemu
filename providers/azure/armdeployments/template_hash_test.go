package armdeployments

import (
	"encoding/json"
	"testing"

	template "github.com/stackshy/cloudemu/v2/internal/armtemplate"
	"github.com/stackshy/cloudemu/v2/services/armdeployments/driver"
)

func TestCalculateTemplateHash(t *testing.T) {
	m := New()

	got, err := m.CalculateTemplateHash(t.Context(), json.RawMessage(`{
		"value": 9007199254740993,
		"resources": [],
		"contentVersion": "1.0.0.0"
	}`))
	if err != nil {
		t.Fatal(err)
	}

	const wantMinified = `{"contentVersion":"1.0.0.0","resources":[],"value":9007199254740993}`
	if got.MinifiedTemplate != wantMinified || got.TemplateHash != "14432678218098717867" {
		t.Errorf("hash result = %+v, want %q and 14432678218098717867", got, wantMinified)
	}

	reordered, err := m.CalculateTemplateHash(t.Context(), json.RawMessage(`{
		"contentVersion": "1.0.0.0",
		"resources": [],
		"value": 9007199254740993
	}`))
	if err != nil {
		t.Fatal(err)
	}

	if *reordered != *got {
		t.Errorf("key order changed the result: %+v then %+v", got, reordered)
	}
}

func TestCalculateTemplateHashMatchesDeploymentHash(t *testing.T) {
	const raw = `{
		"$schema": "https://schema.management.azure.com/schemas/2019-04-01/deploymentTemplate.json#",
		"contentVersion": "1.0.0.0",
		"resources": []
	}`

	parsed, err := template.Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}

	got, err := New().CalculateTemplateHash(t.Context(), json.RawMessage(raw))
	if err != nil {
		t.Fatal(err)
	}

	if got.TemplateHash != parsed.Hash() {
		t.Errorf("calculateTemplateHash = %s, deployment templateHash = %s", got.TemplateHash, parsed.Hash())
	}
}

func TestCalculateTemplateHashRejectsInvalidTemplates(t *testing.T) {
	m := New()

	for _, raw := range []string{``, `{`, `[]`, `null`, `{"resources":[]} trailing`} {
		_, err := m.CalculateTemplateHash(t.Context(), json.RawMessage(raw))
		wantReason(t, err, driver.ReasonInvalidContent)
	}
}
