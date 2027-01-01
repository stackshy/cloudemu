// Package driver defines the interface for the Azure Monitor ARM resources that
// Microsoft.Insights and Microsoft.OperationsManagement own: metric alerts,
// action groups, activity log alerts, autoscale settings, scheduled query rules,
// data collection rules, web tests, solutions, diagnostic settings and action
// group test notifications.
package driver

import (
	"context"
	"time"
)

// ARM resource provider namespaces of the resources.
const (
	ProviderInsights   = "Microsoft.Insights"
	ProviderOperations = "Microsoft.OperationsManagement"
)

// Resource types, spelled as the REST reference spells them.
const (
	TypeMetricAlerts        = "metricAlerts"
	TypeActionGroups        = "actionGroups"
	TypeActivityLogAlerts   = "activityLogAlerts"
	TypeAutoscaleSettings   = "autoscaleSettings"
	TypeScheduledQueryRules = "scheduledQueryRules"
	TypeDataCollectionRules = "dataCollectionRules"
	TypeWebTests            = "webtests"
	TypeSolutions           = "solutions"
)

// Category types of a diagnostic settings category.
const (
	CategoryLogs    = "Logs"
	CategoryMetrics = "Metrics"
)

// Reasons of an InvalidArgument error, for a caller that answers them apart.
const (
	// ReasonInvalidDefinition marks a definition or a setting that breaks a rule
	// of its type.
	ReasonInvalidDefinition = "InvalidDefinition"
	// ReasonInvalidDataFlow marks a data collection rule whose data flows do not
	// match its streams or destinations.
	ReasonInvalidDataFlow = "InvalidDataFlow"
)

// ResourceRef names one resource. Every part matches in any casing.
type ResourceRef struct {
	Subscription  string
	ResourceGroup string
	Type          string
	Name          string
}

// Resource is one ARM resource. Properties holds the caller's properties plus
// the computed ones. Extra holds the other top-level fields a type uses (kind,
// plan, identity, etag).
type Resource struct {
	Subscription  string            `json:"subscription"`
	ResourceGroup string            `json:"resourceGroup"`
	Type          string            `json:"type"`
	Name          string            `json:"name"`
	Location      string            `json:"location,omitempty"`
	Tags          map[string]string `json:"tags,omitempty"`
	Properties    map[string]any    `json:"properties,omitempty"` //clonegen:tree
	Extra         map[string]any    `json:"extra,omitempty"`      //clonegen:tree
}

// ResourceUpdate is a partial update. A field left at its zero value keeps the
// stored one. Properties and Extra merge key by key; Tags, when SetTags is
// true, replace the whole set.
type ResourceUpdate struct {
	Location   string
	SetTags    bool
	Tags       map[string]string
	Properties map[string]any
	Extra      map[string]any
}

// DiagnosticSetting is one diagnostic setting on one resource.
type DiagnosticSetting struct {
	ResourceURI string         `json:"resourceUri"`
	Name        string         `json:"name"`
	Properties  map[string]any `json:"properties"` //clonegen:tree
}

// DiagnosticSettingsCategory is one category a resource type can send. Type is
// CategoryLogs or CategoryMetrics.
type DiagnosticSettingsCategory struct {
	Name   string
	Type   string
	Groups []string
}

// TestNotification is one test-notification run of an action group.
type TestNotification struct {
	ID            string         `json:"id"`
	ActionGroupID string         `json:"actionGroupId"`
	State         string         `json:"state"`
	CreatedTime   time.Time      `json:"createdTime"`
	CompletedTime time.Time      `json:"completedTime"`
	Details       []ActionDetail `json:"details,omitempty"`
}

// ActionDetail is the delivery result for one receiver.
type ActionDetail struct {
	MechanismType string    `json:"mechanismType"`
	Name          string    `json:"name"`
	Status        string    `json:"status"`
	SubState      string    `json:"subState"`
	SendTime      time.Time `json:"sendTime"`
}

// Resources is the ARM resource surface.
type Resources interface {
	// CreateOrUpdateResource validates res, fills in the fields Azure computes
	// and stores it. apiVersion is the request's api-version, which some types
	// report back. It reports whether the resource is new. A metric alert must
	// name existing action groups.
	CreateOrUpdateResource(ctx context.Context, res *Resource, apiVersion string) (*Resource, bool, error)
	// UpdateResource merges update over the stored resource and stores the
	// result under the rules of CreateOrUpdateResource.
	UpdateResource(ctx context.Context, ref ResourceRef, update *ResourceUpdate, apiVersion string) (*Resource, error)
	GetResource(ctx context.Context, ref ResourceRef) (*Resource, error)
	// DeleteResource reports whether the resource existed. An action group that
	// an alert still names cannot be deleted.
	DeleteResource(ctx context.Context, ref ResourceRef) (bool, error)
	// ListResources lists one type in a subscription, narrowed to one resource
	// group when resourceGroup is not empty.
	ListResources(ctx context.Context, subscription, resourceGroup, resourceType string) ([]Resource, error)
}

// DiagnosticSettings is the diagnostic settings surface. resourceURI is the id
// of the resource a setting hangs off.
type DiagnosticSettings interface {
	// CreateOrUpdateDiagnosticSetting reports whether the setting is new.
	CreateOrUpdateDiagnosticSetting(
		ctx context.Context, resourceURI, name string, properties map[string]any,
	) (*DiagnosticSetting, bool, error)
	GetDiagnosticSetting(ctx context.Context, resourceURI, name string) (*DiagnosticSetting, error)
	// DeleteDiagnosticSetting reports whether the setting existed.
	DeleteDiagnosticSetting(ctx context.Context, resourceURI, name string) (bool, error)
	ListDiagnosticSettings(ctx context.Context, resourceURI string) ([]DiagnosticSetting, error)
	// ListDiagnosticSettingsCategories lists the categories the type of
	// resourceURI can send.
	ListDiagnosticSettingsCategories(ctx context.Context, resourceURI string) ([]DiagnosticSettingsCategory, error)
	// GetDiagnosticSettingsCategory returns the named one of those categories,
	// in any casing.
	GetDiagnosticSettingsCategory(ctx context.Context, resourceURI, name string) (*DiagnosticSettingsCategory, error)
}

// TestNotifications is the action group test-notification surface.
type TestNotifications interface {
	// CreateTestNotification runs a test notification for an action group.
	// request is the notification request body.
	CreateTestNotification(ctx context.Context, actionGroup ResourceRef, request map[string]any) (*TestNotification, error)
	GetTestNotification(ctx context.Context, actionGroup ResourceRef, id string) (*TestNotification, error)
}

// Insights is the whole surface a provider implements.
//
//cloudemu:primary
type Insights interface {
	Resources
	DiagnosticSettings
	TestNotifications
}
