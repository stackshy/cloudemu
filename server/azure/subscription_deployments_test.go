package azure_test

import (
	"net/http"
	"testing"
)

// TestSubscriptionDeploymentThroughServerNew drives a subscription-scope
// deployment through the complete server stack (overlays, locks, tags router),
// not the deployments handler alone, and reads back what it created.
func TestSubscriptionDeploymentThroughServerNew(t *testing.T) {
	c := newCasClient(t)

	dep := "/subscriptions/" + casSub + "/providers/Microsoft.Resources/deployments/fromsub"
	body := `{"location":"eastus","properties":{"mode":"Incremental","template":{
	  "$schema":"https://schema.management.azure.com/schemas/2018-05-01/subscriptionDeploymentTemplate.json#",
	  "contentVersion":"1.0.0.0",
	  "resources":[{"type":"Microsoft.Resources/resourceGroups","apiVersion":"2021-04-01","name":"rg-router","location":"eastus"}]}}}`

	code, out := c.do(http.MethodPut, dep, body)
	if code != http.StatusCreated {
		t.Fatalf("PUT = %d %v", code, out)
	}

	props, _ := out["properties"].(map[string]any)
	if props["provisioningState"] != "Succeeded" || out["location"] != "eastus" {
		t.Errorf("deployment = %v", out)
	}

	if _, hasTemplate := props["template"]; hasTemplate {
		t.Errorf("request template was echoed back: %v", props)
	}

	c.wantStatus(http.MethodGet, rgPath("rg-router"), http.StatusOK)
	c.wantStatus(http.MethodGet, dep, http.StatusOK)
	c.wantStatus(http.MethodHead, dep, http.StatusNoContent)
	c.wantStatus(http.MethodDelete, dep, http.StatusAccepted)
	c.wantStatus(http.MethodGet, dep, http.StatusNotFound)
}
