package iam

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/services/iam/driver"
)

// TestEvaluateSessionPolicy: a session policy allows only what it names, the
// inline and the managed ones count together, and a deny in one wins.
func TestEvaluateSessionPolicy(t *testing.T) {
	const (
		readA  = `{"Statement":{"Effect":"Allow","Action":"s3:GetObject","Resource":"arn:aws:s3:::a/*"}}`
		allS3  = `{"Statement":[{"Effect":"Allow","Action":"s3:*","Resource":"*"}]}`
		denyS3 = `{"Statement":[{"Effect":"Allow","Action":"*","Resource":"*"},{"Effect":"Deny","Action":"s3:GetObject","Resource":"*"}]}`
		s3Read = "arn:aws:iam::aws:policy/AmazonS3ReadOnlyAccess"
	)

	m := newTestMock()

	own, err := m.CreatePolicy(t.Context(), driver.PolicyConfig{Name: "all-s3", PolicyDocument: allS3})
	requireNoError(t, err)

	for _, tc := range []struct {
		name, doc, arns, action, resource, service string
		want                                       driver.Decision
	}{
		{name: "none", action: "s3:GetObject", resource: "arn:aws:s3:::b/k", want: driver.DecisionAllowed},
		{name: "inline allows", doc: readA, action: "s3:GetObject", resource: "arn:aws:s3:::a/k", want: driver.DecisionAllowed},
		{name: "other resource", doc: readA, action: "s3:GetObject", resource: "arn:aws:s3:::b/k", want: driver.DecisionImplicitDeny},
		{name: "unknown resource", doc: readA, action: "s3:GetObject", want: driver.DecisionImplicitDeny},
		{name: "deny", doc: denyS3, action: "s3:GetObject", resource: "arn:aws:s3:::a/k", want: driver.DecisionExplicitDeny},
		{
			name: "managed adds to inline", doc: readA, arns: own.ARN, action: "s3:PutObject", resource: "arn:aws:s3:::b/k",
			want: driver.DecisionAllowed,
		},
		{name: "AWS managed", arns: s3Read, action: "s3:GetObject", resource: "arn:aws:s3:::b/k", want: driver.DecisionAllowed},
		{name: "AWS managed, write", arns: s3Read, action: "s3:PutObject", resource: "arn:aws:s3:::b/k", want: driver.DecisionImplicitDeny},
		{
			name: "missing managed", arns: "arn:aws:iam::123456789012:policy/none", action: "s3:GetObject", resource: "arn:aws:s3:::b/k",
			want: driver.DecisionImplicitDeny,
		},
		{name: "whole service", doc: allS3, service: "s3", want: driver.DecisionAllowed},
		{name: "part of the service", doc: readA, service: "s3", want: driver.DecisionImplicitDeny},
		{name: "no service name", doc: allS3, service: "s*", want: driver.DecisionImplicitDeny},
	} {
		got := m.EvaluateSessionPolicy(t.Context(), &driver.SessionPolicyRequest{
			Policy: tc.doc, PolicyARNs: tc.arns, Service: tc.service,
			EvalRequest: driver.EvalRequest{Action: tc.action, Resource: tc.resource, ResourceKnown: tc.resource != ""},
		})
		if got != tc.want {
			t.Errorf("%s: %s, want %s", tc.name, got, tc.want)
		}
	}
}
