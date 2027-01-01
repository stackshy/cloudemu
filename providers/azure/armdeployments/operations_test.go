package armdeployments

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/armdeployments/driver"
)

// TestWhatIfOperation: the operation of a preview carries the result its
// Location URL answers.
func TestWhatIfOperation(t *testing.T) {
	m := New()
	scope := deploymentPath("sub-1", "rg", "d")
	in := &driver.WhatIfInput{Scope: scope, Planned: []driver.PlannedResource{{ID: "/x", ReadErr: errGone}}}

	out, err := m.WhatIf(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}

	s, ok := m.whatIfOperation(t.Context(), in, out)
	if !ok || s.Type != OperationWhatIf || s.ResultPath != s.Name || s.Target != scope || s.Parent != "sub-1" {
		t.Errorf("start = %+v, %v", s, ok)
	}

	var got driver.WhatIfResult
	if err := json.Unmarshal(s.Result, &got); err != nil || !reflect.DeepEqual(&got, out) {
		t.Errorf("result = %s, %v; want %+v", s.Result, err, out)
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
