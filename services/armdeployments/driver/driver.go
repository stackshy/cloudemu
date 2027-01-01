// Package driver defines the interface for Azure Resource Manager deployment
// records (Microsoft.Resources/deployments).
package driver

import (
	"context"
	"encoding/json"
	"strings"
	"time"
)

// Parameter is one resolved deployment parameter. A secure parameter keeps its
// type but never its value.
type Parameter struct {
	Type   string
	Value  any //clonegen:tree
	Secure bool
}

// Output is one evaluated template output. A stored secure output keeps its
// type but not its value.
type Output struct {
	Type  string
	Value any //clonegen:tree
}

// Secure reports whether o is a SecureString or a SecureObject.
func (o Output) Secure() bool { return strings.HasPrefix(o.Type, "Secure") }

// Operation records what a deployment did to one resource.
type Operation struct {
	// ProvisioningOperation is what was done: Create, which is the default, or
	// Delete, for a resource a Complete-mode deployment removed.
	ProvisioningOperation string
	OperationID           string
	ResourceID            string
	ResourceType          string
	ResourceName          string
	State                 string
	StatusCode            string
	ErrorCode             string
	ErrorMessage          string
	Timestamp             time.Time
	DurationMillis        int64
	ServiceRequestID      string
}

// Dependency is one template resource and the template resources it waited on.
type Dependency struct {
	ID           string
	ResourceType string
	ResourceName string
	DependsOn    []string
}

// ErrorDetail is one entry of a failed deployment's error details.
type ErrorDetail struct {
	Code    string
	Message string
	Target  string
}

// Deployment is one deployment record, at resource-group scope or, with an
// empty ResourceGroup, at subscription scope.
type Deployment struct {
	Subscription  string
	ResourceGroup string
	Name          string
	// Location is where a subscription-scope deployment stores its data; empty
	// at resource-group scope.
	Location string
	Tags     map[string]string

	// Template is the document exactly as submitted. Parameters are kept only
	// as resolved values, with secure values left out.
	Template json.RawMessage

	ResolvedParameters map[string]Parameter
	Mode               string
	ProvisioningState  string
	Timestamp          time.Time
	DurationMillis     int64
	CorrelationID      string
	TemplateHash       string

	Outputs         map[string]Output
	OutputResources []string
	Dependencies    []Dependency
	Operations      []Operation

	ErrorCode    string
	ErrorMessage string
	ErrorDetails []ErrorDetail
}

// Deployments keeps the deployment records. A deployment is named by its
// subscription, resource group (empty at subscription scope) and name, matched
// in any casing. The server evaluates templates and runs them.
//
//cloudemu:primary
type Deployments interface {
	// CreateOrUpdateDeployment stores a finished deployment and reports whether
	// it replaced one.
	CreateOrUpdateDeployment(ctx context.Context, d *Deployment) (existed bool, err error)
	GetDeployment(ctx context.Context, subscription, resourceGroup, name string) (*Deployment, error)
	// DeleteDeployment reports whether the deployment existed.
	DeleteDeployment(ctx context.Context, subscription, resourceGroup, name string) (bool, error)
	// ListDeployments lists the deployments of one scope, newest first.
	ListDeployments(ctx context.Context, subscription, resourceGroup string) ([]Deployment, error)
	// CancelDeployment stops a running deployment. One that has finished is
	// refused with ReasonCannotBeCancelled.
	CancelDeployment(ctx context.Context, subscription, resourceGroup, name string) error
	// GetDeploymentOperation returns an operation and its deployment. An id the
	// deployment does not have is NotFound with ReasonOperationNotFound.
	GetDeploymentOperation(ctx context.Context, subscription, resourceGroup, name, id string) (*Deployment, *Operation, error)
	// WhatIf predicts what a deployment would change, without changing
	// anything, and starts the operation that keeps the result.
	WhatIf(ctx context.Context, in *WhatIfInput) (*WhatIfResult, error)
}

// History is what the template engine reads while it runs another operation. It
// takes no context: a fault on the deployment operations must not change which
// resources a Complete-mode deployment deletes.
type History interface {
	// Recorded returns the stored deployment, if there is one.
	Recorded(subscription, resourceGroup, name string) (*Deployment, bool)
}

// Rules checks a request before the template engine runs it. It takes no
// context: the checks are part of the deployment, which has its own operation.
type Rules interface {
	// DeploymentMode returns the mode in Azure's casing. Complete works for a
	// resource group only.
	DeploymentMode(resourceGroup, mode string) (string, error)
	// DeploymentLocation returns the region a subscription deployment is stored
	// in. It has to be a region, and stays that of an earlier deployment with
	// the name.
	DeploymentLocation(subscription, name, location string) (string, error)
}

// The reasons of refusing a deployment call.
const (
	ReasonInvalidContent       = "InvalidRequestContent"
	ReasonLocationNotAvailable = "LocationNotAvailableForResourceGroup"
	ReasonInvalidLocation      = "InvalidDeploymentLocation"
	ReasonNotFound             = "DeploymentNotFound"
	ReasonOperationNotFound    = "DeploymentOperationNotFound"
	ReasonCannotBeCancelled    = "DeploymentCannotBeCancelled"
)
