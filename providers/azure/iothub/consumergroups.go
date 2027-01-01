package iothub

import (
	"context"
	"sort"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/iothub/driver"
)

const (
	// defaultConsumerGroup is the built-in consumer group seeded at hub create.
	defaultConsumerGroup = "$Default"
)

// consumerGroupKey is the case-insensitive store key for a consumer group under a
// hub.
func consumerGroupKey(sub, rg, hub, name string) string {
	return hubKey(sub, rg, hub) + "/" + strings.ToLower(name)
}

// seedDefaultConsumerGroup creates the built-in $Default consumer group for a
// freshly created hub. The caller holds the write lock.
func (m *Mock) seedDefaultConsumerGroup(sub, rg, hub string) {
	k := consumerGroupKey(sub, rg, hub, defaultConsumerGroup)
	m.consumerGroups.Set(k, &driver.ConsumerGroup{
		Subscription:  sub,
		ResourceGroup: rg,
		HubName:       hub,
		Name:          defaultConsumerGroup,
		Etag:          idgen.SyntheticGUID("iothub/cg-etag/" + k),
	})
}

// CreateOrUpdateConsumerGroup creates a consumer group under a hub. The parent
// hub must exist: otherwise it returns a NotFound error (the wire layer maps it
// to ParentResourceNotFound). The etag is minted once at create and preserved.
// It returns the stored consumer group and whether it was newly created.
func (m *Mock) CreateOrUpdateConsumerGroup(
	_ context.Context, sub, rg, hub, name string,
) (driver.ConsumerGroup, bool, error) {
	if err := validateConsumerGroup(sub, rg, hub, name); err != nil {
		return driver.ConsumerGroup{}, false, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.hubs.Has(hubKey(sub, rg, hub)) {
		return driver.ConsumerGroup{}, false, cerrors.Newf(cerrors.NotFound, "iot hub %q not found", hub)
	}

	k := consumerGroupKey(sub, rg, hub, name)

	existing, existed := m.consumerGroups.Get(k)
	created := !existed

	c := driver.ConsumerGroup{Subscription: sub, ResourceGroup: rg, HubName: hub, Name: name}
	if existed {
		c.Etag = existing.Etag
	} else {
		c.Etag = idgen.SyntheticGUID("iothub/cg-etag/" + k)
	}

	m.consumerGroups.Set(k, &c)

	return c, created, nil
}

// GetConsumerGroup returns the named consumer group, or a NotFound error.
func (m *Mock) GetConsumerGroup(_ context.Context, sub, rg, hub, name string) (driver.ConsumerGroup, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	c, ok := m.consumerGroups.Get(consumerGroupKey(sub, rg, hub, name))
	if !ok {
		return driver.ConsumerGroup{}, cerrors.Newf(cerrors.NotFound, "consumer group %q not found", name)
	}

	return *c, nil
}

// DeleteConsumerGroup removes the named consumer group, reporting whether it
// existed.
func (m *Mock) DeleteConsumerGroup(ctx context.Context, sub, rg, hub, name string) (_ bool, err error) {
	defer m.Extensions().Deleted(ctx, &err, sub, rg, "Microsoft.Devices/IotHubs/eventHubEndpoints/ConsumerGroups", hub, "events", name)

	m.mu.Lock()
	defer m.mu.Unlock()

	return m.consumerGroups.Delete(consumerGroupKey(sub, rg, hub, name)), nil
}

// ListConsumerGroups returns every consumer group under a hub, sorted by name.
// The parent hub must exist: otherwise it returns a NotFound error.
func (m *Mock) ListConsumerGroups(_ context.Context, sub, rg, hub string) ([]driver.ConsumerGroup, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if !m.hubs.Has(hubKey(sub, rg, hub)) {
		return nil, cerrors.Newf(cerrors.NotFound, "iot hub %q not found", hub)
	}

	prefix := hubKey(sub, rg, hub) + "/"

	var out []driver.ConsumerGroup

	for k, c := range m.consumerGroups.All() {
		if strings.HasPrefix(k, prefix) {
			out = append(out, *c)
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out, nil
}

// validateConsumerGroup rejects a consumer group create with missing fields.
func validateConsumerGroup(sub, rg, hub, name string) error {
	switch {
	case sub == "":
		return cerrors.New(cerrors.InvalidArgument, "subscription is required")
	case rg == "":
		return cerrors.New(cerrors.InvalidArgument, "resource group is required")
	case hub == "":
		return cerrors.New(cerrors.InvalidArgument, "hub name is required")
	case name == "":
		return cerrors.New(cerrors.InvalidArgument, "consumer group name is required")
	default:
		return nil
	}
}
