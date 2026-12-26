package armdeployments

import (
	"encoding/json"
	"testing"
)

// TestRecordWhatIfOperation: the operation of a preview carries the result its
// Location URL answers.
func TestRecordWhatIfOperation(t *testing.T) {
	m := New()
	scope := deploymentPath("sub-1", "rg", "d")

	res := WhatIfResult{Status: "Succeeded"}
	res.Properties.Changes = []WhatIfChange{{ResourceID: "/x", ChangeType: "Create"}}

	out, err := m.RecordWhatIf(t.Context(), scope, res)
	if err != nil {
		t.Fatal(err)
	}

	s, ok := m.recordWhatIfOperation(t.Context(), scope, res, out)
	if !ok || s.Type != OperationWhatIf || s.ResultPath != s.Name || s.Target != scope || s.Parent != "sub-1" {
		t.Errorf("start = %+v, %v", s, ok)
	}

	var got WhatIfResult
	if err := json.Unmarshal(s.Result, &got); err != nil || len(got.Properties.Changes) != 1 {
		t.Errorf("result = %s, %v", s.Result, err)
	}
}

// TestPutDeploymentOperation: a failed deployment's operation has its error.
func TestPutDeploymentOperation(t *testing.T) {
	m := New()
	d := &Deployment{
		Subscription: "sub-1", Name: "d", CorrelationID: "C-1", ErrorCode: "DeploymentFailed", ErrorMessage: "boom",
		ErrorDetails: []ErrorDetail{{Code: "Conflict", Message: "taken"}},
	}

	s, ok := m.putDeploymentOperation(t.Context(), d, false)
	if !ok || s.Err == nil || s.Err.Reason != "DeploymentFailed" || s.Err.Message != "boom" {
		t.Fatalf("start = %+v, %v", s, ok)
	}

	if want := "/subscriptions/sub-1/providers/microsoft.resources/deployments/d/operationstatuses/op-c-1"; s.Name != want {
		t.Errorf("name = %q, want %q", s.Name, want)
	}

	var details []ErrorDetail
	if err := json.Unmarshal(s.Detail, &details); err != nil || len(details) != 1 || details[0].Code != "Conflict" {
		t.Errorf("detail = %s, %v", s.Detail, err)
	}
}
