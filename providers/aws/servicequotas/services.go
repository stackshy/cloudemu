package servicequotas

import (
	"context"
	"maps"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/services/servicequotas/driver"
)

// ListServices returns one page of the built-in services and every other
// service with at least one quota, ordered by code. A built-in service can be
// without quotas.
func (m *Mock) ListServices(_ context.Context, in *driver.ListServicesInput) (services []driver.Service, next string, err error) {
	in = orZero(in)

	if err := validate(pageSize(&in.Page)); err != nil {
		return nil, "", err
	}

	all := m.services()

	return pageOf(all, func(i int) []string { return []string{all[i].Code} }, pagination.Ascending, &in.Page)
}

func (m *Mock) services() []driver.Service {
	m.mu.RLock()
	defer m.mu.RUnlock()

	builtIn := serviceNames()
	names := maps.Clone(builtIn)

	for k := range m.custom {
		q := m.custom[k]
		if _, ok := builtIn[q.ServiceCode]; ok {
			continue
		}

		// Quotas of one service normally agree on its name. If they do not, the
		// smallest non-empty one wins, so the result does not depend on map order.
		if cur, ok := names[q.ServiceCode]; !ok || cur == "" || (q.ServiceName != "" && q.ServiceName < cur) {
			names[q.ServiceCode] = q.ServiceName
		}
	}

	out := make([]driver.Service, 0, len(names))
	for code, name := range names {
		out = append(out, driver.Service{Code: code, Name: name})
	}

	slices.SortFunc(out, func(a, b driver.Service) int { return strings.Compare(a.Code, b.Code) })

	return out
}

// knownService refuses a service code ListServices does not return; "" stands
// for every service. The caller holds mu.
func (m *Mock) knownService(code string) error {
	if _, ok := serviceNames()[code]; ok || code == "" {
		return nil
	}

	for k := range m.custom {
		if m.custom[k].ServiceCode == code {
			return nil
		}
	}

	return cerrors.Newf(cerrors.NotFound, "no service with service code %s", code)
}
