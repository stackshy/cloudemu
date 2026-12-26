package armdeployments

import (
	"encoding/json"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/armdeployments/driver"
)

// TestRecordWhatIfOperation: the operation of a preview carries the result its
// Location URL answers.
func TestRecordWhatIfOperation(t *testing.T) {
	m := New()
	scope := deploymentPath("sub-1", "rg", "d")

	res := &driver.WhatIfResult{Status: "Succeeded"}
	res.Properties.Changes = []driver.WhatIfChange{{ResourceID: "/x", ChangeType: "Create"}}

	out, err := m.RecordWhatIf(t.Context(), scope, res)
	if err != nil {
		t.Fatal(err)
	}

	s, ok := m.recordWhatIfOperation(t.Context(), scope, res, out)
	if !ok || s.Type != OperationWhatIf || s.ResultPath != s.Name || s.Target != scope || s.Parent != "sub-1" {
		t.Errorf("start = %+v, %v", s, ok)
	}

	var got driver.WhatIfResult
	if err := json.Unmarshal(s.Result, &got); err != nil || len(got.Properties.Changes) != 1 {
		t.Errorf("result = %s, %v", s.Result, err)
	}
}

// TestCreateOrUpdateDeploymentOperation: a failed deployment's operation has its error.
func TestCreateOrUpdateDeploymentOperation(t *testing.T) {
	m := New()
	d := &driver.Deployment{
		Subscription: "sub-1", Name: "d", CorrelationID: "C-1", ErrorCode: "DeploymentFailed", ErrorMessage: "boom",
		ErrorDetails: []driver.ErrorDetail{{Code: "Conflict", Message: "taken"}},
	}

	s, ok := m.createOrUpdateDeploymentOperation(t.Context(), d, false)
	if !ok || s.Err == nil || s.Err.Reason != "DeploymentFailed" || s.Err.Message != "boom" {
		t.Fatalf("start = %+v, %v", s, ok)
	}

	if want := "/subscriptions/sub-1/providers/microsoft.resources/deployments/d/operationstatuses/op-c-1"; s.Name != want {
		t.Errorf("name = %q, want %q", s.Name, want)
	}

	var details []driver.ErrorDetail
	if err := json.Unmarshal(s.Detail, &details); err != nil || len(details) != 1 || details[0].Code != "Conflict" {
		t.Errorf("detail = %s, %v", s.Detail, err)
	}
}
