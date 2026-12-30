package driver

import (
	"context"
	"errors"
)

// ErrGCPFingerprintMismatch is returned by an update whose fingerprint no longer
// matches the stored resource. The wire layer answers it with 412.
var ErrGCPFingerprintMismatch = errors.New("fingerprint either invalid or resource has changed")

// GCPBodyValidator is an OPTIONAL, type-asserted capability implemented only by
// the GCP load-balancer provider. It checks the name and enum fields of a
// backend service or forwarding rule request body, whose records are kept in the
// portable target group and load balancer stores.
type GCPBodyValidator interface {
	// ValidateGCPBody rejects a request body with an invalid name or enum value.
	// insert requires the name; a patch or update may omit it.
	ValidateGCPBody(ctx context.Context, collection string, body map[string]any, insert bool) error
}

// GCPSecurityPolicyRules is an OPTIONAL, type-asserted capability implemented
// only by the GCP load-balancer provider. It edits the rules of a Cloud Armor
// security policy (compute.securityPolicies addRule, patchRule, removeRule,
// getRule). Rules are identified by their priority.
type GCPSecurityPolicyRules interface {
	AddGCPSecurityPolicyRule(ctx context.Context, scope, policy string, rule map[string]any) error
	PatchGCPSecurityPolicyRule(ctx context.Context, scope, policy string, priority int, rule map[string]any) error
	RemoveGCPSecurityPolicyRule(ctx context.Context, scope, policy string, priority int) error
	GetGCPSecurityPolicyRule(ctx context.Context, scope, policy string, priority int) (map[string]any, error)
}

// GCPNetworkEndpointStore is an OPTIONAL, type-asserted capability implemented
// only by the GCP load-balancer provider. It manages the endpoints attached to a
// network endpoint group.
type GCPNetworkEndpointStore interface {
	AttachGCPNetworkEndpoints(ctx context.Context, scope, group string, endpoints []map[string]any) error
	DetachGCPNetworkEndpoints(ctx context.Context, scope, group string, endpoints []map[string]any) error
	ListGCPNetworkEndpoints(ctx context.Context, scope, group string) ([]map[string]any, error)
}

// GCPSSLPolicyCatalog is an OPTIONAL, type-asserted capability implemented only
// by the GCP load-balancer provider.
type GCPSSLPolicyCatalog interface {
	// ListSSLPolicyFeatures returns the cipher suites a custom SSL policy may list
	// (compute.sslPolicies.listAvailableFeatures).
	ListSSLPolicyFeatures(ctx context.Context) ([]string, error)
}
