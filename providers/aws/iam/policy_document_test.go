package iam

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/iam/driver"
)

func TestCheckPolicyDocument(t *testing.T) {
	m := New(config.NewOptions())

	for doc, ok := range map[string]bool{
		"": true, `{"Statement":[]}`: true, "not json": false, "[]": false, "{}": false, `{"Statement":null}`: false,
	} {
		for _, kind := range []driver.PolicyDocumentKind{
			driver.ManagedPolicyDocument, driver.InlinePolicyDocument, driver.TrustPolicyDocument,
		} {
			err := m.CheckPolicyDocument(t.Context(), kind, doc)
			if ok != (err == nil) || (!ok && !errors.IsInvalidArgument(err)) {
				t.Errorf("document %q of kind %d: %v, want ok %t", doc, kind, err, ok)
			}
		}
	}
}

func TestCheckAuthorizationDetailsFilter(t *testing.T) {
	m := New(config.NewOptions())

	if err := m.CheckAuthorizationDetailsFilter(t.Context(), []string{"User", "AWSManagedPolicy"}); err != nil {
		t.Error(err)
	}

	if err := m.CheckAuthorizationDetailsFilter(t.Context(), []string{"User", "Robot"}); !errors.IsInvalidArgument(err) {
		t.Errorf("unknown kind = %v, want InvalidArgument", err)
	}
}

func TestSimulateNeedsActions(t *testing.T) {
	m := New(config.NewOptions())

	if _, err := m.SimulatePrincipalPolicy(t.Context(), "arn:aws:iam::123456789012:user/x", nil, nil, nil, nil); !errors.IsInvalidArgument(err) {
		t.Errorf("principal without actions = %v, want InvalidArgument", err)
	}

	if _, err := m.SimulateCustomPolicy(t.Context(), nil, []string{"s3:GetObject"}, nil, nil); !errors.IsInvalidArgument(err) {
		t.Errorf("custom without policies = %v, want InvalidArgument", err)
	}
}
