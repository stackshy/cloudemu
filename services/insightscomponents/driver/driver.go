// Package driver defines the interface for Azure Application Insights
// components (Microsoft.Insights/components), their billing features and their
// API keys.
package driver

import (
	"cmp"
	"context"
	"strings"
)

// ReasonAPIKeyNotFound is the reason of a NotFound error about an API key, not
// its component.
const ReasonAPIKeyNotFound = "APIKeyNotFound"

// ComponentRef names one component. Every part matches in any casing.
type ComponentRef struct {
	Subscription  string
	ResourceGroup string
	Name          string
}

// Component is an Application Insights component. InstrumentationKey, AppID,
// TenantID and CreationDate are set once, at create.
type Component struct {
	Subscription  string
	ResourceGroup string
	Name          string
	Location      string
	Kind          string
	Tags          map[string]string

	InstrumentationKey string
	AppID              string
	TenantID           string
	CreationDate       string

	// Props are the writable properties (Application_Type, RetentionInDays, ...)
	// with the defaults filled in.
	Props map[string]any //clonegen:tree

	// Billing holds the billing features as last written, nil until the first
	// write.
	Billing map[string]any //clonegen:tree

	// APIKeys are the component's API keys, in creation order.
	APIKeys []APIKey
}

// ConnectionString returns the connection string Azure derives from the
// component. The endpoints name the region without spaces.
func (c *Component) ConnectionString() string {
	region := cmp.Or(strings.ToLower(strings.ReplaceAll(c.Location, " ", "")), "westus2")

	return "InstrumentationKey=" + c.InstrumentationKey +
		";IngestionEndpoint=https://" + region + ".in.applicationinsights.azure.com/" +
		";LiveEndpoint=https://" + region + ".livediagnostics.monitor.azure.com/" +
		";ApplicationId=" + c.AppID
}

// APIKey is one API key of a component. Key is the secret, which Azure returns
// only when the key is created.
type APIKey struct {
	ID                    string   `json:"id"`
	Name                  string   `json:"name"`
	Key                   string   `json:"key"`
	CreatedDate           string   `json:"createdDate"`
	LinkedReadProperties  []string `json:"linkedReadProperties,omitempty"`
	LinkedWriteProperties []string `json:"linkedWriteProperties,omitempty"`
}

// ComponentInput is the writable part of a component. Properties Azure computes
// are ignored.
type ComponentInput struct {
	Location   string
	Kind       string
	Tags       map[string]string
	Properties map[string]any
}

// BillingFeaturesInput is the writable part of the billing features. A field
// left nil, or a volume cap key left out, gets its default.
type BillingFeaturesInput struct {
	CurrentBillingFeatures []string
	DataVolumeCap          map[string]any
}

// APIKeyInput describes a new API key. Each linked property is a path under the
// component's own resource id.
type APIKeyInput struct {
	Name                  string
	LinkedReadProperties  []string
	LinkedWriteProperties []string
}

// Components is the Application Insights control plane.
//
//cloudemu:primary
type Components interface {
	// CreateOrUpdateComponent replaces the writable part of a component. The
	// computed fields, the billing features and the API keys of an existing one
	// stay.
	CreateOrUpdateComponent(ctx context.Context, ref ComponentRef, in *ComponentInput) (*Component, error)
	// UpdateComponent merges in over an existing component: an empty Location or
	// Kind and nil Tags keep the stored value, Tags replace the whole set and
	// Properties merge key by key.
	UpdateComponent(ctx context.Context, ref ComponentRef, in *ComponentInput) (*Component, error)
	GetComponent(ctx context.Context, ref ComponentRef) (*Component, error)
	// DeleteComponent reports whether the component existed.
	DeleteComponent(ctx context.Context, ref ComponentRef) (bool, error)
	// ListComponents lists a subscription's components, narrowed to one resource
	// group when resourceGroup is not empty.
	ListComponents(ctx context.Context, subscription, resourceGroup string) ([]Component, error)

	GetBillingFeatures(ctx context.Context, ref ComponentRef) (map[string]any, error)
	UpdateBillingFeatures(ctx context.Context, ref ComponentRef, in *BillingFeaturesInput) (map[string]any, error)

	CreateAPIKey(ctx context.Context, ref ComponentRef, in *APIKeyInput) (*APIKey, error)
	GetAPIKey(ctx context.Context, ref ComponentRef, keyID string) (*APIKey, error)
	ListAPIKeys(ctx context.Context, ref ComponentRef) ([]APIKey, error)
	// DeleteAPIKey returns the deleted key.
	DeleteAPIKey(ctx context.Context, ref ComponentRef, keyID string) (*APIKey, error)
}
