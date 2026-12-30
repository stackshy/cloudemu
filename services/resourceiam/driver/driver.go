// Package driver defines the resource policies of GCP services with no IAM
// model of their own: the google.iam.v1 verbs getIamPolicy, setIamPolicy and
// testIamPermissions on a resource named by its full name, for example
// "projects/p/instances/i".
package driver

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// StaleEtag is the error of a setIamPolicy whose etag no longer matches the
// stored policy. Real GCP answers it with 409 ABORTED.
func StaleEtag() error {
	return cerrors.New(cerrors.Aborted, "there were concurrent policy changes; "+
		"please retry the whole read-modify-write with the new etag")
}

// Expr is a google.type.Expr binding condition.
type Expr struct {
	Expression  string `json:"expression,omitempty"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	Location    string `json:"location,omitempty"`
}

// Binding grants role to members, optionally under a condition.
type Binding struct {
	Role      string   `json:"role,omitempty"`
	Members   []string `json:"members,omitempty"`
	Condition *Expr    `json:"condition,omitempty"`
}

// AuditLogConfig is one log type of an audit config.
type AuditLogConfig struct {
	LogType         string   `json:"logType,omitempty"`
	ExemptedMembers []string `json:"exemptedMembers,omitempty"`
}

// AuditConfig is the audit logging configuration for one service.
type AuditConfig struct {
	Service         string           `json:"service,omitempty"`
	AuditLogConfigs []AuditLogConfig `json:"auditLogConfigs,omitempty"`
}

// Policy is a google.iam.v1 Policy.
type Policy struct {
	Version      int           `json:"version,omitempty"`
	Bindings     []Binding     `json:"bindings,omitempty"`
	AuditConfigs []AuditConfig `json:"auditConfigs,omitempty"`
	Etag         string        `json:"etag,omitempty"`
}

// ResourceIAM keeps one policy per resource name. The caller checks that the
// resource exists.
//
//cloudemu:primary
type ResourceIAM interface {
	// GetIamPolicy returns the policy of name, or version 1 with the initial
	// etag when none was ever set.
	GetIamPolicy(ctx context.Context, name string) (Policy, error)
	// SetIamPolicy writes p and returns the stored policy with its new etag.
	// updateMask is the FieldMask of the request; empty means "bindings,etag".
	// A stale etag is cerrors.Aborted.
	SetIamPolicy(ctx context.Context, name string, p Policy, updateMask string) (Policy, error)
	// TestIamPermissions returns the permissions the caller holds on name.
	TestIamPermissions(ctx context.Context, name string, permissions []string) ([]string, error)
	// DeleteIamPolicies drops the policy of name and of every resource below
	// it, so a recreated resource starts with an empty policy.
	DeleteIamPolicies(ctx context.Context, name string)
}
