package vpclattice

import (
	"context"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/vpclattice/driver"
)

func accessLogSubNotFound(id string) error {
	return errors.Newf(errors.NotFound, "access log subscription %q not found", id)
}

func (m *Mock) CreateAccessLogSubscription(
	_ context.Context, resourceIdentifier, destinationARN, logType string, tags map[string]string,
) (*driver.AccessLogSubscription, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.loggableResourceExists(resourceIdentifier) {
		return nil, errors.Newf(errors.NotFound, "resource %q not found", resourceIdentifier)
	}

	id, err := idgen.GenerateLongID("als-")
	if err != nil {
		return nil, err
	}

	a := &driver.AccessLogSubscription{
		ID:                    id,
		ARN:                   m.arn("accesslogsubscription/" + id),
		DestinationARN:        destinationARN,
		ResourceID:            idFromIdentifier(resourceIdentifier),
		ResourceARN:           resourceIdentifier,
		ServiceNetworkLogType: logType,
		CreatedAt:             m.now(),
		LastUpdatedAt:         m.now(),
	}
	m.accessLogSubs.Set(id, a)
	m.writeTags(a.ARN, tags)

	out := *a.Clone()

	return &out, nil
}

func (m *Mock) GetAccessLogSubscription(_ context.Context, identifier string) (*driver.AccessLogSubscription, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	id := idFromIdentifier(identifier)

	a, ok := m.accessLogSubs.Get(id)
	if !ok {
		return nil, accessLogSubNotFound(id)
	}

	out := *a.Clone()

	return &out, nil
}

func (m *Mock) UpdateAccessLogSubscription(
	_ context.Context, identifier, destinationARN string,
) (*driver.AccessLogSubscription, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	id := idFromIdentifier(identifier)

	var a *driver.AccessLogSubscription

	if found, _ := m.accessLogSubs.Mutate(id, func(p **driver.AccessLogSubscription) error {
		a = *p
		if destinationARN != "" {
			a.DestinationARN = destinationARN
		}

		a.LastUpdatedAt = m.now()

		return nil
	}); !found {
		return nil, accessLogSubNotFound(id)
	}

	out := *a.Clone()

	return &out, nil
}

func (m *Mock) DeleteAccessLogSubscription(_ context.Context, identifier string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	id := idFromIdentifier(identifier)

	if !m.accessLogSubs.Has(id) {
		return accessLogSubNotFound(id)
	}

	m.accessLogSubs.Delete(id)

	return nil
}

func (m *Mock) ListAccessLogSubscriptions(_ context.Context) ([]driver.AccessLogSubscription, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	return sortedValues(m.accessLogSubs.All(), cloneAccessLogSub), nil
}

func cloneAccessLogSub(x *driver.AccessLogSubscription) driver.AccessLogSubscription {
	return *x.Clone()
}
