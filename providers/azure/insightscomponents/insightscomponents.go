// Package insightscomponents is the in-memory backend of Azure Application
// Insights components (Microsoft.Insights/components), their billing features
// and their API keys.
package insightscomponents

import (
	"context"
	"crypto/sha256"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/insightscomponents/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// creationDateFormat is the offset form Azure emits for CreationDate and an API
// key's createdDate (e.g. 2017-01-24T01:05:38.5934061+00:00).
const creationDateFormat = "2006-01-02T15:04:05.9999999-07:00"

// Property defaults documented for Microsoft.Insights/components. A create that
// omits one reads back what Azure fills in, so a Terraform plan does not drift.
const (
	defaultAppType       = "web"
	defaultFlowType      = "Bluefield"
	defaultRequestSource = "rest"
	defaultRetentionDays = 90
	defaultIngestionMode = "ApplicationInsights"
	accessEnabled        = "Enabled"
)

var _ driver.Components = (*Mock)(nil)

// Mock is the component store, keyed case-insensitively by the component's full
// (subscription, resourceGroup, name) scope: a component name is unique only
// within its resource group.
type Mock struct {
	containers.Reporter

	store *memstore.Store[driver.Component]
	clock config.Clock

	writes *memstore.Counter // of the whole state, for Generation
}

// New returns an empty component store whose create times come from clock.
func New(clock config.Clock) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{writes: writes, store: memstore.New[driver.Component](counted), clock: clock}
}

func (m *Mock) now() string { return m.clock.Now().UTC().Format(creationDateFormat) }

func key(ref driver.ComponentRef) string {
	return strings.ToLower(ref.Subscription + "/" + ref.ResourceGroup + "/" + ref.Name)
}

func notFound(ref driver.ComponentRef) error {
	return cerrors.Newf(cerrors.NotFound,
		"The Resource 'Microsoft.Insights/components/%s' under resource group '%s' was not found.", ref.Name, ref.ResourceGroup)
}

// mutate edits the component under the store lock and returns a copy of the
// result.
func (m *Mock) mutate(ref driver.ComponentRef, edit func(*driver.Component) error) (*driver.Component, error) {
	var out driver.Component

	found, err := m.store.Mutate(key(ref), func(c *driver.Component) error {
		if err := edit(c); err != nil {
			return err
		}

		out = c.Clone()

		return nil
	})
	if err != nil {
		return nil, err
	}

	if !found {
		return nil, notFound(ref)
	}

	return &out, nil
}

// CreateOrUpdateComponent stores a component. A new one gets its instrumentation
// key, app id, tenant id and creation date; Azure never lets a later write
// change them, so an existing one keeps its own.
func (m *Mock) CreateOrUpdateComponent(
	_ context.Context, ref driver.ComponentRef, in *driver.ComponentInput,
) (*driver.Component, error) {
	for {
		fresh := m.newComponent(ref, in)
		if m.store.SetIfAbsent(key(ref), fresh) {
			out := fresh.Clone()

			return &out, nil
		}

		c, err := m.mutate(ref, func(c *driver.Component) error {
			fresh.InstrumentationKey, fresh.AppID = c.InstrumentationKey, c.AppID
			fresh.TenantID, fresh.CreationDate = c.TenantID, c.CreationDate
			fresh.Billing, fresh.APIKeys = c.Billing, c.APIKeys
			*c = fresh

			return nil
		})

		// The component went away between the two steps: create it.
		if !cerrors.IsNotFound(err) {
			return c, err
		}
	}
}

func (m *Mock) newComponent(ref driver.ComponentRef, in *driver.ComponentInput) driver.Component {
	id := componentID(ref)

	return driver.Component{
		Subscription:       ref.Subscription,
		ResourceGroup:      ref.ResourceGroup,
		Name:               ref.Name,
		Location:           in.Location,
		Kind:               in.Kind,
		Tags:               cloneTags(in.Tags),
		InstrumentationKey: stableGUID("appinsights-ikey", id),
		AppID:              stableGUID("appinsights-appid", id),
		TenantID:           stableGUID("appinsights-tenant", ref.Subscription),
		CreationDate:       m.now(),
		Props:              withDefaults(in.Properties),
	}
}

// UpdateComponent merges in over the stored component.
func (m *Mock) UpdateComponent(
	_ context.Context, ref driver.ComponentRef, in *driver.ComponentInput,
) (*driver.Component, error) {
	return m.mutate(ref, func(c *driver.Component) error {
		if c.Props == nil {
			c.Props = map[string]any{}
		}

		setWritable(c.Props, in.Properties)

		if in.Location != "" {
			c.Location = in.Location
		}

		if in.Kind != "" {
			c.Kind = in.Kind
		}

		if in.Tags != nil {
			c.Tags = cloneTags(in.Tags)
		}

		return nil
	})
}

// GetComponent returns one component.
func (m *Mock) GetComponent(_ context.Context, ref driver.ComponentRef) (*driver.Component, error) {
	c, ok := m.store.Get(key(ref))
	if !ok {
		return nil, notFound(ref)
	}

	out := c.Clone()

	return &out, nil
}

// DeleteComponent removes a component, reporting whether it existed.
func (m *Mock) DeleteComponent(ctx context.Context, ref driver.ComponentRef) (_ bool, err error) {
	defer m.Extensions().Deleted(ctx, &err, ref.Subscription, ref.ResourceGroup, "Microsoft.Insights/components", ref.Name)

	return m.store.Delete(key(ref)), nil
}

// ListComponents returns the components of a subscription, narrowed to one
// resource group when resourceGroup is not empty, sorted by group and name.
func (m *Mock) ListComponents(_ context.Context, subscription, resourceGroup string) ([]driver.Component, error) {
	found := m.store.Filter(func(_ string, c driver.Component) bool {
		return strings.EqualFold(c.Subscription, subscription) &&
			(resourceGroup == "" || strings.EqualFold(c.ResourceGroup, resourceGroup))
	})

	keys := slices.Sorted(maps.Keys(found))

	out := make([]driver.Component, 0, len(keys))
	for _, k := range keys {
		out = append(out, found[k].Clone())
	}

	return out, nil
}

// Purge deletes every component of a resource group.
func (m *Mock) Purge(_ context.Context, in scope.Scope) error {
	_, err := m.store.DeleteWhere(func(_ string, c driver.Component) (bool, error) {
		return strings.EqualFold(c.Subscription, in.Subscription) && strings.EqualFold(c.ResourceGroup, in.ResourceGroup), nil
	})

	return err
}

func componentID(ref driver.ComponentRef) string {
	return idgen.AzureID(ref.Subscription, ref.ResourceGroup, "Microsoft.Insights", "components", ref.Name)
}

// stableGUID derives a GUID from parts, so a component that is deleted and
// created again gets the same keys. Every component of a subscription reports
// the same tenant id for the same reason.
func stableGUID(parts ...string) string {
	h := sha256.Sum256([]byte(strings.Join(parts, "/")))

	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", h[0:4], h[4:6], h[6:8], h[8:10], h[10:16])
}

// cloneTags copies a tag map; an empty one clears the set.
func cloneTags(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}

	return maps.Clone(in)
}

// withDefaults returns a copy of the writable properties with the documented
// defaults filled in.
func withDefaults(props map[string]any) map[string]any {
	out := map[string]any{
		"Application_Type":                defaultAppType,
		"Flow_Type":                       defaultFlowType,
		"Request_Source":                  defaultRequestSource,
		"RetentionInDays":                 defaultRetentionDays,
		"IngestionMode":                   defaultIngestionMode,
		"publicNetworkAccessForIngestion": accessEnabled,
		"publicNetworkAccessForQuery":     accessEnabled,
	}

	setWritable(out, props)

	return out
}

// setWritable copies each writable property of props into dst. The ones Azure
// computes are dropped, so a caller can never pin an InstrumentationKey or AppId.
func setWritable(dst, props map[string]any) {
	for k, v := range props {
		switch strings.ToLower(k) {
		case "instrumentationkey", "appid", "applicationid", "connectionstring", "provisioningstate", "creationdate", "tenantid":
		default:
			dst[k] = memstore.CloneTree(v)
		}
	}
}
