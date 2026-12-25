// Package armdeployments holds Azure Resource Manager deployment records
// (Microsoft.Resources/deployments) in a persisted store, so serve --persist
// keeps a deployment's history, outputs and operations across a restart. The
// ARM wire handler in server/azure/deployments owns request semantics and
// template evaluation.
package armdeployments

import (
	"encoding/json"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
)

// Parameter is one resolved deployment parameter. A secure parameter keeps its
// type but never its value.
type Parameter struct {
	Type   string
	Value  any
	Secure bool
}

// Output is one evaluated template output.
type Output struct {
	Type  string
	Value any
}

// Operation records what a deployment did to one resource.
type Operation struct {
	// ProvisioningOperation is what was done: Create (also when empty, as in
	// records saved before the field existed) or Delete, for a resource a
	// Complete-mode deployment removed.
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

// Mock is the deployment store, keyed case-insensitively by (subscription,
// resource group, name), as ARM resolves them.
//
//cloudemu:nointercept H1-def-driverless-providers: no driver interface
type Mock struct {
	mu    sync.Mutex
	store *memstore.Store[Deployment]
}

// New returns an empty deployment store.
func New() *Mock {
	return &Mock{store: memstore.New[Deployment]()}
}

func key(sub, rg, name string) string {
	return strings.ToLower(sub) + "\x00" + strings.ToLower(rg) + "\x00" + strings.ToLower(name)
}

// Put creates or replaces a deployment, reporting whether it replaced one.
func (m *Mock) Put(d *Deployment) (existed bool) {
	m.mu.Lock()
	defer m.mu.Unlock()

	k := key(d.Subscription, d.ResourceGroup, d.Name)
	existed = m.store.Has(k)
	m.store.Set(k, *d)

	return existed
}

// Get returns the deployment at (sub, rg, name).
func (m *Mock) Get(sub, rg, name string) (Deployment, bool) {
	return m.store.Get(key(sub, rg, name))
}

// Delete removes a deployment, reporting whether it existed.
func (m *Mock) Delete(sub, rg, name string) bool {
	return m.store.Delete(key(sub, rg, name))
}

// List returns the deployments of one resource group, newest first.
func (m *Mock) List(sub, rg string) []Deployment {
	prefix := strings.ToLower(sub) + "\x00" + strings.ToLower(rg) + "\x00"

	var out []Deployment

	all := m.store.All()

	for k := range all {
		if strings.HasPrefix(k, prefix) {
			out = append(out, all[k])
		}
	}

	sort.Slice(out, func(i, j int) bool {
		if !out[i].Timestamp.Equal(out[j].Timestamp) {
			return out[i].Timestamp.After(out[j].Timestamp)
		}

		return out[i].Name < out[j].Name
	})

	return out
}

// DeleteGroup removes every deployment of a resource group.
func (m *Mock) DeleteGroup(sub, rg string) {
	list := m.List(sub, rg)

	for i := range list {
		m.Delete(list[i].Subscription, list[i].ResourceGroup, list[i].Name)
	}
}
