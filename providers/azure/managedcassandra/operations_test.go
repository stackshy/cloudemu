package managedcassandra

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// TestInvokeCommandOperation: the operation of a command carries its output,
// which the Location URL answers once polled.
func TestInvokeCommandOperation(t *testing.T) {
	m := New(config.NewOptions())
	ctx := scope.WithSubscription(t.Context(), "sub-1")

	s, ok := m.invokeCommandOperation(ctx, "rg", "cas", "nodetool status", "10.0.0.1", "UN 10.0.0.1")
	if !ok || s.Type != OperationInvokeCommand || s.ResultPath != s.Name || s.Parent != "sub-1" {
		t.Errorf("start = %+v, %v", s, ok)
	}

	if !strings.HasPrefix(s.Name, "/subscriptions/sub-1/providers/microsoft.documentdb/locations/global/operationstatuses/") {
		t.Errorf("name = %q", s.Name)
	}

	var out string
	if err := json.Unmarshal(s.Result, &out); err != nil || out != "UN 10.0.0.1" {
		t.Errorf("result = %s, %v; want the command output", s.Result, err)
	}
}
