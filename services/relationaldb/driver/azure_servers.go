package driver

import (
	"context"
	"fmt"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// ARM error codes of the Azure database services.
const (
	AzureCodeNameAlreadyExists              = "NameAlreadyExists"
	AzureCodeServerNameAlreadyExists        = "ServerNameAlreadyExists"
	AzureCodeInvalidServerName              = "InvalidServerName"
	AzureCodeInvalidParameterValue          = "InvalidParameterValue"
	AzureCodeInvalidBackupRetentionPeriod   = "InvalidBackupRetentionPeriod"
	AzureCodeInvalidDiffBackupIntervalHours = "InvalidDiffBackupIntervalHours"
	AzureCodeLongTermRetentionMissingWeek   = "LongTermRetentionMissingWeekOfYear"
	AzureCodeLongTermRetentionInvalid       = "LongTermRetentionPolicyInvalid"
	AzureCodeFirewallRuleNotIPv4            = "FirewallRuleNotIPv4Address"
	AzureCodeFirewallRuleInvalidRange       = "FirewallRuleInvalidRange"
)

// AzureServerError is a canonical error that names the ARM error code Azure
// answers with. It unwraps to the canonical error, so a caller that checks only
// that code keeps working.
type AzureServerError struct {
	Code string
	err  *cerrors.Error
}

// AzureErrorf returns an error with the canonical code and the ARM error code.
func AzureErrorf(code cerrors.Code, armCode, format string, args ...any) error {
	return &AzureServerError{Code: armCode, err: cerrors.New(code, fmt.Sprintf(format, args...))}
}

func (e *AzureServerError) Error() string { return e.err.Error() }

// Unwrap exposes the canonical error.
func (e *AzureServerError) Unwrap() error { return e.err }

// ARMCode returns the ARM error code.
func (e *AzureServerError) ARMCode() string { return e.Code }

// ScopedClusters is an OPTIONAL capability, discovered by type assertion. It
// changes or deletes a server only when it belongs to the given subscription
// and resource group, and reports NotFound otherwise. The check and the change
// happen under one lock.
type ScopedClusters interface {
	ModifyClusterInScope(ctx context.Context, id string, filter scope.Scope, input ModifyInstanceInput) (*Cluster, error)
	DeleteClusterInScope(ctx context.Context, id string, filter scope.Scope) error
}

// ScopedManagedInstances is the managed instance side of ScopedClusters.
// UpdateManagedInstance is already scoped by its config.
type ScopedManagedInstances interface {
	DeleteManagedInstanceInScope(ctx context.Context, name string, filter scope.Scope) error
}

// DatabaseRetentionPatches is an OPTIONAL Azure SQL capability, discovered by
// type assertion. A patch keeps the stored value of every zero field. Reading
// and writing happen under one lock, so concurrent patches of different fields
// all take effect.
type DatabaseRetentionPatches interface {
	PatchShortTermRetention(ctx context.Context, p *ShortTermRetentionPolicy) (*ShortTermRetentionPolicy, error)
	PatchLongTermRetention(ctx context.Context, p *LongTermRetentionPolicy) (*LongTermRetentionPolicy, error)
}

// NameAvailability is the answer to a global server name check. Reason is empty
// for an available name, otherwise "AlreadyExists" or "Invalid".
type NameAvailability struct {
	Name      string
	Available bool
	Reason    string
	Message   string
}

// ServerNameChecker is an OPTIONAL capability, discovered by type assertion.
type ServerNameChecker interface {
	CheckServerName(ctx context.Context, name string) (*NameAvailability, error)
}

// ServerAdministratorConfig describes a Microsoft Entra administrator to set on
// a PostgreSQL Flexible Server.
type ServerAdministratorConfig struct {
	Server        string
	ObjectID      string
	PrincipalName string
	PrincipalType string
	TenantID      string
}

// ServerAdministrator is a Microsoft Entra administrator, keyed by the object
// id of the principal. A server can have several.
type ServerAdministrator struct {
	Server        string
	ObjectID      string
	PrincipalName string
	PrincipalType string
	TenantID      string
	ARN           string
}

// ServerAdministrators is an OPTIONAL PostgreSQL Flexible Server capability,
// discovered by type assertion.
type ServerAdministrators interface {
	SetServerAdministrator(ctx context.Context, cfg ServerAdministratorConfig) (*ServerAdministrator, error)
	GetServerAdministrator(ctx context.Context, server, objectID string) (*ServerAdministrator, error)
	ListServerAdministrators(ctx context.Context, server string) ([]ServerAdministrator, error)
	DeleteServerAdministrator(ctx context.Context, server, objectID string) error
}

// VirtualEndpointConfig describes a virtual endpoint to create or update.
// Members names the server the read-only endpoint points to.
type VirtualEndpointConfig struct {
	Server       string
	Name         string
	EndpointType string
	Members      []string
}

// VirtualEndpoint is a PostgreSQL Flexible Server read-write and read-only
// listener pair. Members holds the primary server, then the replica the
// read-only listener points to, if any. Hosts holds the two DNS names.
type VirtualEndpoint struct {
	Server       string
	Name         string
	EndpointType string
	Members      []string
	Hosts        []string
	ARN          string
}

// VirtualEndpoints is an OPTIONAL PostgreSQL Flexible Server capability,
// discovered by type assertion.
type VirtualEndpoints interface {
	SetVirtualEndpoint(ctx context.Context, cfg VirtualEndpointConfig) (*VirtualEndpoint, error)
	UpdateVirtualEndpoint(ctx context.Context, cfg VirtualEndpointConfig) (*VirtualEndpoint, error)
	GetVirtualEndpoint(ctx context.Context, server, name string) (*VirtualEndpoint, error)
	ListVirtualEndpoints(ctx context.Context, server string) ([]VirtualEndpoint, error)
	DeleteVirtualEndpoint(ctx context.Context, server, name string) error
}
