// Package applicationgateway provides an in-memory implementation of the Azure
// Application Gateway (Microsoft.Network/applicationGateways) store. The ARM
// gateway is stored natively (its deeply-nested, cross-referenced shape has no
// cross-cloud equivalent), keyed by (resourceGroup, name).
package applicationgateway

import (
	"context"
	"strings"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/applicationgateway/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Compile-time check that Mock implements the Azure Application Gateway store.
var _ driver.AzureApplicationGateways = (*Mock)(nil)

// Mock is an in-memory Azure Application Gateway store.
type Mock struct {
	containers.Reporter

	gws  *memstore.Store[driver.AzureAppGateway]
	opts *config.Options

	writes *memstore.Counter // of the whole state, for Generation
}

// New creates a new Application Gateway mock with the given options.
func New(opts *config.Options) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes: writes,
		gws:    memstore.New[driver.AzureAppGateway](counted),
		opts:   opts,
	}
}

// gwKey keys the store by (resourceGroup, name). ARM names are case-insensitive,
// so the key is lower-cased to resolve differently-cased GET/DELETE requests to
// the same gateway and keep a re-PUT an in-place update rather than a duplicate.
// Only the map key is normalized; the stored body preserves the original casing.
func gwKey(sub, rg, name string) string {
	return scope.ARMKey(sub, strings.ToLower(rg)+"/"+strings.ToLower(name))
}

// sub is the subscription of the call about (rg, name), see scope.SubscriptionHolding.
func (m *Mock) sub(ctx context.Context, rg, name string) string {
	return scope.SubscriptionHolding(ctx, m.gws, m.opts.AccountID, strings.ToLower(rg)+"/"+strings.ToLower(name))
}

// CreateOrUpdateAzureApplicationGateway stores gw as a full replace and reports
// whether it did not previously exist.
//
//nolint:gocritic // hugeParam: value carries maps/slices copied defensively below.
func (m *Mock) CreateOrUpdateAzureApplicationGateway(
	ctx context.Context, rg, name string, gw driver.AzureAppGateway,
) (*driver.AzureAppGateway, bool, error) {
	sub := m.sub(ctx, rg, name)
	if name == "" {
		return nil, false, cerrors.New(cerrors.InvalidArgument, "application gateway name is required")
	}

	prev, existed := m.gws.Get(gwKey(sub, rg, name))

	stored := cloneGateway(gw)
	stored.Name = name
	stored.ResourceGroup = rg
	stored.Subscription = sub

	// operationalState is read-only: a PUT keeps the current state, and a new
	// gateway starts Running.
	stored.OperationalState = driver.AppGatewayRunning
	if existed && prev.OperationalState != "" {
		stored.OperationalState = prev.OperationalState
	}

	m.gws.Set(gwKey(sub, rg, name), stored)

	out := cloneGateway(stored)

	return &out, !existed, nil
}

// GetAzureApplicationGateway returns the stored gateway.
func (m *Mock) GetAzureApplicationGateway(ctx context.Context, rg, name string) (*driver.AzureAppGateway, error) {
	sub := m.sub(ctx, rg, name)
	gw, ok := m.gws.Get(gwKey(sub, rg, name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "application gateway %q not found", name)
	}

	out := cloneGateway(gw)

	return &out, nil
}

// GetAzureApplicationGatewayChild returns one child of a nested collection.
func (m *Mock) GetAzureApplicationGatewayChild(
	ctx context.Context, rg, name, collection, child string,
) (*driver.AzureAppGatewayChild, error) {
	gw, err := m.GetAzureApplicationGateway(ctx, rg, name)
	if err != nil {
		return nil, err
	}

	children := gw.Collections[collection]
	for i := range children {
		if strings.EqualFold(children[i].Name, child) {
			return &children[i], nil
		}
	}

	return nil, cerrors.NewReasonf(cerrors.NotFound, driver.ReasonChildNotFound, "%s %s not found", collection, child)
}

// SetAzureApplicationGatewayOperationalState records a stop or start action.
func (m *Mock) SetAzureApplicationGatewayOperationalState(
	ctx context.Context, rg, name, state string,
) (*driver.AzureAppGateway, error) {
	sub := m.sub(ctx, rg, name)
	if state != driver.AppGatewayRunning && state != driver.AppGatewayStopped {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "operational state %q is not Running or Stopped", state)
	}

	var out driver.AzureAppGateway

	found := m.gws.Update(gwKey(sub, rg, name), func(gw driver.AzureAppGateway) driver.AzureAppGateway {
		cp := cloneGateway(gw)
		cp.OperationalState = state
		out = cloneGateway(cp)

		return cp
	})
	if !found {
		return nil, cerrors.Newf(cerrors.NotFound, "application gateway %q not found", name)
	}

	return &out, nil
}

// DeleteAzureApplicationGateway removes the stored gateway.
func (m *Mock) DeleteAzureApplicationGateway(ctx context.Context, rg, name string) (err error) {
	sub := m.sub(ctx, rg, name)
	defer m.Extensions().Deleted(ctx, &err, sub, rg, "Microsoft.Network/applicationGateways", name)

	if !m.gws.Delete(gwKey(sub, rg, name)) {
		return cerrors.Newf(cerrors.NotFound, "application gateway %q not found", name)
	}

	return nil
}

// ListAzureApplicationGateways returns the gateways in rg, or all when rg is
// empty (subscription-wide list).
func (m *Mock) ListAzureApplicationGateways(ctx context.Context, rg string) ([]driver.AzureAppGateway, error) {
	all := m.gws.SortedValues()

	out := make([]driver.AzureAppGateway, 0, len(all))

	for i := range all {
		if rg != "" && !strings.EqualFold(all[i].ResourceGroup, rg) || !scope.Lists(ctx, all[i].Subscription) {
			continue
		}

		out = append(out, cloneGateway(all[i]))
	}

	return out, nil
}

// cloneGateway deep-copies a gateway so stored and returned values never alias a
// caller's maps or slices.
//
//nolint:gocritic // hugeParam: clone by value is the intent.
func cloneGateway(gw driver.AzureAppGateway) driver.AzureAppGateway {
	out := gw
	out.Zones = append([]string(nil), gw.Zones...)
	out.Identity = cloneAnyMap(gw.Identity)
	out.OtherProps = cloneAnyMap(gw.OtherProps)
	out.Tags = cloneStringMap(gw.Tags)
	out.Collections = cloneCollections(gw.Collections)

	return out
}

// cloneCollections deep-copies the modeled nested collections, preserving item
// order within each collection.
func cloneCollections(in map[string][]driver.AzureAppGatewayChild) map[string][]driver.AzureAppGatewayChild {
	if in == nil {
		return nil
	}

	out := make(map[string][]driver.AzureAppGatewayChild, len(in))

	for key, children := range in {
		copies := make([]driver.AzureAppGatewayChild, len(children))
		for i := range children {
			copies[i] = driver.AzureAppGatewayChild{
				Name:       children[i].Name,
				Properties: cloneAnyMap(children[i].Properties),
			}
		}

		out[key] = copies
	}

	return out
}

// cloneAnyMap deep-copies a generic JSON map so no request-owned map or slice is
// aliased into the store.
func cloneAnyMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}

	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = cloneAnyValue(v)
	}

	return out
}

// cloneAnyValue recursively deep-copies a decoded JSON value.
func cloneAnyValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		return cloneAnyMap(t)
	case []any:
		out := make([]any, len(t))
		for i := range t {
			out[i] = cloneAnyValue(t[i])
		}

		return out
	default:
		return v
	}
}

// cloneStringMap copies a string map, or returns nil for an empty one.
func cloneStringMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}

	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}

	return out
}
