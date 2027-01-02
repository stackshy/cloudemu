package eventhub

import (
	"context"
	"maps"
	"slices"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/eventhub/driver"
)

// defaultConsumerGroup is the consumer group every event hub has.
const defaultConsumerGroup = "$Default"

// CreateOrUpdateConsumerGroup creates a consumer group or replaces its
// metadata.
func (m *Mock) CreateOrUpdateConsumerGroup(
	_ context.Context, ref driver.HubRef, name, userMetadata string,
) (*driver.ConsumerGroup, error) {
	now := m.opts.Clock.Now().UTC()

	var out driver.ConsumerGroup

	err := m.mutateHub(ref, func(hub *hubData, tier string) error {
		key := name
		cg, ok := hub.ConsumerGroups[key]
		if !ok {
			for existingName, existing := range hub.ConsumerGroups {
				if equal(existingName, name) {
					key, cg, ok = existingName, existing, true
					break
				}
			}
		}
		if !ok {
			if equal(tier, "Basic") && len(hub.ConsumerGroups) > 0 {
				return cerrors.New(cerrors.InvalidArgument, "A Basic event hub supports only one consumer group.")
			}

			cg = driver.ConsumerGroup{Name: name, CreatedAt: now}
		}

		cg.UserMetadata = userMetadata
		cg.UpdatedAt = now
		hub.ConsumerGroups[key] = cg
		out = cg

		return nil
	})
	if err != nil {
		return nil, err
	}

	return &out, nil
}

// GetConsumerGroup returns one consumer group.
func (m *Mock) GetConsumerGroup(_ context.Context, ref driver.HubRef, name string) (*driver.ConsumerGroup, error) {
	hub, err := m.hub(ref)
	if err != nil {
		return nil, err
	}

	cg, ok := hub.ConsumerGroups[name]
	if !ok {
		return nil, cerrors.New(cerrors.NotFound, "consumer group not found: "+name)
	}

	return &cg, nil
}

// DeleteConsumerGroup deletes a consumer group. $Default cannot be deleted.
func (m *Mock) DeleteConsumerGroup(ctx context.Context, ref driver.HubRef, name string) (_ bool, err error) {
	defer m.Extensions().Deleted(ctx, &err, ref.Namespace.Subscription, ref.Namespace.ResourceGroup,
		"Microsoft.EventHub/namespaces/eventhubs/consumergroups",
		ref.Namespace.Name, ref.Name, name)

	existed := false

	err = m.mutateHub(ref, func(hub *hubData, _ string) error {
		if equal(name, defaultConsumerGroup) {
			return cerrors.New(cerrors.InvalidArgument, "The default consumer group '$Default' cannot be deleted.")
		}

		_, existed = hub.ConsumerGroups[name]
		delete(hub.ConsumerGroups, name)

		return nil
	})

	return existed, err
}

// ListConsumerGroups returns the consumer groups of an event hub, ordered by
// name.
func (m *Mock) ListConsumerGroups(_ context.Context, ref driver.HubRef) ([]driver.ConsumerGroup, error) {
	hub, err := m.hub(ref)
	if err != nil {
		return nil, err
	}

	out := make([]driver.ConsumerGroup, 0, len(hub.ConsumerGroups))
	for _, name := range slices.Sorted(maps.Keys(hub.ConsumerGroups)) {
		out = append(out, hub.ConsumerGroups[name])
	}

	return out, nil
}
