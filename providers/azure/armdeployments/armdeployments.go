// Package armdeployments holds Azure Resource Manager deployment records
// (Microsoft.Resources/deployments) in a persisted store, so serve --persist
// keeps a deployment's history, outputs and operations across a restart. The
// ARM wire handler in server/azure/deployments evaluates the templates, runs the
// deployments and reads what a What-If preview compares; the comparison is here.
package armdeployments

import (
	"context"
	"sort"
	"strings"
	"sync"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/armdeployments/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

var (
	_ driver.Deployments    = (*Mock)(nil)
	_ driver.History        = (*Mock)(nil)
	_ driver.Rules          = (*Mock)(nil)
	_ driver.TemplateHasher = (*Mock)(nil)
)

// Mock is the deployment store, keyed case-insensitively by (subscription,
// resource group, name), as ARM resolves them.
type Mock struct {
	containers.Reporter

	mu    sync.Mutex
	store *memstore.Store[driver.Deployment]

	writes *memstore.Counter // of the whole state, for Generation
}

// New returns an empty deployment store.
func New() *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{writes: writes, store: memstore.New[driver.Deployment](counted)}
}

func key(sub, rg, name string) string {
	return strings.ToLower(sub) + "\x00" + strings.ToLower(rg) + "\x00" + strings.ToLower(name)
}

// CreateOrUpdateDeployment stores a deployment, reporting whether it replaced
// one. ARM doesn't save the value of a secure output.
//
//cloudemu:operation arm
func (m *Mock) CreateOrUpdateDeployment(_ context.Context, d *driver.Deployment) (existed bool, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	k := key(d.Subscription, d.ResourceGroup, d.Name)
	existed = m.store.Has(k)
	stored := d.Clone()

	for name, o := range stored.Outputs {
		if o.Secure() {
			stored.Outputs[name] = driver.Output{Type: o.Type}
		}
	}

	m.store.Set(k, stored)

	return existed, nil
}

// GetDeployment returns the deployment at (sub, rg, name).
func (m *Mock) GetDeployment(_ context.Context, sub, rg, name string) (*driver.Deployment, error) {
	return m.deployment(sub, rg, name)
}

// Recorded returns the deployment at (sub, rg, name), if there is one.
//
//cloudemu:nointercept the template engine reads it inside a deployment; a fault must not change what the engine deletes
func (m *Mock) Recorded(sub, rg, name string) (*driver.Deployment, bool) {
	d, ok := m.store.Get(key(sub, rg, name))
	if !ok {
		return nil, false
	}

	out := view(&d)

	return &out, true
}

// DeleteDeployment removes a deployment, reporting whether it existed.
//
//cloudemu:operation arm
func (m *Mock) DeleteDeployment(ctx context.Context, sub, rg, name string) (_ bool, err error) {
	defer m.Extensions().Deleted(ctx, &err, sub, rg, "Microsoft.Resources/deployments", name)

	return m.store.Delete(key(sub, rg, name)), nil
}

// ListDeployments returns the deployments of one scope, newest first.
func (m *Mock) ListDeployments(_ context.Context, sub, rg string) ([]driver.Deployment, error) {
	prefix := key(sub, rg, "")

	var out []driver.Deployment

	all := m.store.All()

	for k := range all {
		if strings.HasPrefix(k, prefix) {
			d := all[k]
			out = append(out, view(&d))
		}
	}

	sort.Slice(out, func(i, j int) bool {
		if !out[i].Timestamp.Equal(out[j].Timestamp) {
			return out[i].Timestamp.After(out[j].Timestamp)
		}

		return out[i].Name < out[j].Name
	})

	return out, nil
}

// Purge removes every deployment of a resource group.
func (m *Mock) Purge(_ context.Context, in scope.Scope) error {
	prefix := key(in.Subscription, in.ResourceGroup, "")

	for k := range m.store.All() {
		if strings.HasPrefix(k, prefix) {
			m.store.Delete(k)
		}
	}

	return nil
}
