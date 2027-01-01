package rpregistration

import (
	_ "embed" // api_versions.json is embedded.
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/rpregistration/driver"
)

// apiVersionsJSON holds the api-versions of every resource type, by namespace
// and type, from the specifications Azure publishes. internal/azurespecgen
// writes it.
//
//go:embed api_versions.json
var apiVersionsJSON []byte

// dateLen is the length of the date an api-version starts with.
const dateLen = len(time.DateOnly)

// The namespaces of the Resource Manager, in lower case.
const (
	authorizationNamespace = "microsoft.authorization"
	resourcesNamespace     = "microsoft.resources"
)

// catalog is the parsed api_versions.json. It is shared and read-only.
type catalog struct {
	namespaces []string // in the order of ListProviders
	providers  map[string]*providerTypes
}

// providerTypes are the types of one namespace, by lower-case name. The
// versions of a type are in ascending order; all holds those of every type.
type providerTypes struct {
	namespace string
	names     []string
	versions  map[string][]string
	all       []string
}

var loadCatalog = sync.OnceValue(parseCatalog) //nolint:gochecknoglobals // immutable catalog, parsed once

// parseCatalog parses the embedded catalog. A parse failure is a build defect,
// so it panics.
func parseCatalog() *catalog {
	var raw map[string]map[string][]string
	if err := json.Unmarshal(apiVersionsJSON, &raw); err != nil {
		panic(fmt.Sprintf("rpregistration: api_versions.json: %v", err))
	}

	c := &catalog{namespaces: sortedFold(raw), providers: make(map[string]*providerTypes, len(raw))}

	for namespace, types := range raw {
		p := &providerTypes{namespace: namespace, names: sortedFold(types), versions: make(map[string][]string, len(types))}
		for name, versions := range types {
			p.versions[strings.ToLower(name)] = versions
			p.all = append(p.all, versions...)
		}

		slices.Sort(p.all)
		p.all = slices.Compact(p.all)

		c.providers[strings.ToLower(namespace)] = p
	}

	return c
}

func sortedFold[V any](m map[string]V) []string {
	return slices.SortedFunc(maps.Keys(m), func(a, b string) int {
		return strings.Compare(strings.ToLower(a), strings.ToLower(b))
	})
}

// initialState is the state a subscription starts with. The namespaces of the
// Resource Manager itself are always registered, see
// https://learn.microsoft.com/en-us/azure/azure-resource-manager/management/azure-services-resource-providers.
// So are the ones nearly every subscription uses.
func initialState(namespace string) string {
	switch strings.ToLower(namespace) {
	case "microsoft.adhybridhealthservice", authorizationNamespace, "microsoft.billing", "microsoft.commerce",
		"microsoft.consumption", "microsoft.costmanagement", "microsoft.features", "microsoft.marketplaceordering",
		"microsoft.portal", "microsoft.resourcegraph", resourcesNamespace, "microsoft.serialconsole", "microsoft.support",
		"microsoft.compute", "microsoft.insights", "microsoft.network", "microsoft.storage":
		return driver.StateRegistered
	}

	return driver.StateNotRegistered
}

func locationsOf(namespace string) []string {
	switch strings.ToLower(namespace) {
	case resourcesNamespace, authorizationNamespace:
		return []string{"global"}
	}

	return []string{"eastus", "westus", "westeurope"}
}

func (p *providerTypes) provider() driver.Provider {
	out := driver.Provider{
		Namespace: p.namespace, State: initialState(p.namespace), ResourceTypes: make([]driver.ResourceType, 0, len(p.names)),
	}

	for _, name := range p.names {
		versions := slices.Clone(p.versions[strings.ToLower(name)])
		slices.Reverse(versions)

		out.ResourceTypes = append(out.ResourceTypes, driver.ResourceType{
			Name: name, Locations: locationsOf(p.namespace), APIVersions: versions,
		})
	}

	return out
}

// known returns the types of the path typ that the catalog has, the deepest
// first: servers/databases, then servers.
func (p *providerTypes) known(typ string) []string {
	var out []string

	for typ = strings.ToLower(typ); typ != ""; {
		if _, ok := p.versions[typ]; ok {
			out = append(out, typ)
		}

		i := strings.LastIndexByte(typ, '/')
		typ = typ[:max(i, 0)]
	}

	return out
}

// versionsOf returns the versions a request for resourceType may have, and the
// type of the catalog that serves it with its own versions, the last of which
// is the newest. ok is false for a type the namespace does not have.
//
// The same word can be a type and an action of its parent, so the versions of
// the parents count too. A poll of an operation carries the version of the call
// that started it, which can be of any type; the specifications of many
// namespaces leave the poll out, so its type is "".
func (p *providerTypes) versionsOf(resourceType string) (accepted, own []string, typ string, ok bool) {
	if isPoll(resourceType) {
		return p.all, p.all, "", true
	}

	known := p.known(resourceType)
	if len(known) == 0 {
		return nil, nil, "", false
	}

	for _, t := range known {
		accepted = append(accepted, p.versions[t]...)
	}

	return accepted, p.versions[known[0]], known[0], true
}

// isPoll reports a type operations are polled under, such as
// locations/operationStatuses.
func isPoll(resourceType string) bool {
	typ := strings.ToLower(resourceType)
	last := typ[strings.LastIndexByte(typ, '/')+1:]

	return strings.HasPrefix(typ, "locations/") || strings.Contains(last, "operation")
}

// ListProviders returns every resource provider Azure publishes.
//
//cloudemu:nointercept a read of static data
func (*Mock) ListProviders() []driver.Provider {
	c := loadCatalog()
	out := make([]driver.Provider, 0, len(c.namespaces))

	for _, namespace := range c.namespaces {
		out = append(out, c.providers[strings.ToLower(namespace)].provider())
	}

	return out
}

// GetProvider returns one resource provider.
//
//cloudemu:nointercept a read of static data
func (*Mock) GetProvider(namespace string) (*driver.Provider, bool) {
	p, ok := loadCatalog().providers[strings.ToLower(namespace)]
	if !ok {
		return nil, false
	}

	out := p.provider()

	return &out, true
}

// CheckNamespace refuses a namespace Azure does not have.
//
//cloudemu:nointercept a read of static data
func (m *Mock) CheckNamespace(namespace string) error {
	if _, ok := m.GetProvider(namespace); !ok {
		return invalidNamespace(namespace)
	}

	return nil
}

// invalidNamespace is the error for a namespace Azure does not have.
func invalidNamespace(namespace string) error {
	return cerrors.NewReasonf(cerrors.NotFound, driver.ReasonInvalidNamespace, "The resource namespace '%s' is invalid.", namespace)
}

// InitialState returns the state a namespace has in a new subscription.
//
//cloudemu:nointercept a read of static data
func (*Mock) InitialState(namespace string) (name, state string, ok bool) {
	p, ok := loadCatalog().providers[strings.ToLower(namespace)]
	if !ok {
		return "", "", false
	}

	return p.namespace, initialState(p.namespace), true
}

// newVersionLog returns a function that logs once per type. What it logged is
// no state of the cloud, so snapshots leave it out.
func newVersionLog() func(typ, version, newest string) {
	var logged sync.Map

	return func(typ, version, newest string) {
		if _, again := logged.LoadOrStore(typ, version); !again {
			slog.Warn("azure: api-version is newer than any known one, served like the newest",
				"type", typ, "api-version", version, "newest", newest)
		}
	}
}

// LatestAPIVersion returns the newest stable api-version of a full type, or its
// newest preview when it has no stable one.
//
//cloudemu:nointercept a read of static data
func (*Mock) LatestAPIVersion(resourceType string) string {
	namespace, typ, _ := strings.Cut(resourceType, "/")

	p, ok := loadCatalog().providers[strings.ToLower(namespace)]
	if !ok {
		return ""
	}

	known := p.known(typ)
	if len(known) == 0 {
		return ""
	}

	versions := p.versions[known[0]]

	for _, v := range slices.Backward(versions) {
		if len(v) == dateLen {
			return v
		}
	}

	return versions[len(versions)-1]
}

// CheckAPIVersion refuses a namespace, a type or an api-version Azure does not
// have. A version newer than the catalog passes, so a newer SDK keeps working;
// the first one of a type is logged.
//
//cloudemu:nointercept the admit stage runs it on every request; a registration fault must not break other operations
func (m *Mock) CheckAPIVersion(namespace, resourceType, version string) error {
	p, ok := loadCatalog().providers[strings.ToLower(namespace)]
	if !ok {
		return invalidNamespace(namespace)
	}

	accepted, own, typ, ok := p.versionsOf(resourceType)
	if !ok {
		return cerrors.NewReasonf(cerrors.NotFound, driver.ReasonInvalidResourceType,
			"The resource type '%s' could not be found in the namespace '%s' for api version '%s'.", resourceType, namespace, version)
	}

	if slices.ContainsFunc(accepted, func(v string) bool { return strings.EqualFold(v, version) }) {
		return nil
	}

	if newest := own[len(own)-1]; version[:min(dateLen, len(version))] > newest[:dateLen] {
		if typ != "" {
			m.logNewer(p.namespace+"/"+typ, version, newest)
		}

		return nil
	}

	return cerrors.NewReasonf(cerrors.InvalidArgument, driver.ReasonNoRegisteredProvider,
		"No registered resource provider found for API version '%s' for type '%s'. The supported api-versions are '%s'.",
		version, resourceType, strings.Join(own, ", "))
}
