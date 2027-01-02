// Package signalr provides an in-memory mock of Azure SignalR Service
// (Microsoft.SignalRService/signalR), the ARM control plane only. It manages
// the signalR resource lifecycle (create/update/get/delete/list) and the
// listKeys and regenerateKey actions; the data plane (a running SignalR hub, negotiate, websocket
// traffic) is out of scope.
//
// A signalR resource carries a set of computed, service-minted fields that MUST
// stay stable for the lifetime of the resource so infrastructure-as-code tools
// (Terraform's azurerm_signalr_service) see no drift on re-plan:
//   - hostName: "<name>.service.signalr.net", deterministic from the name.
//   - externalIP / publicPort / serverPort: the resource's network coordinates.
//   - provisioningState: "Succeeded" once provisioning completes.
//   - primaryKey / secondaryKey and their connection strings.
//   - identity.principalId / identity.tenantId for a system-assigned identity.
//   - sku.tier / sku.size, derived from the sku name (Standard_S1 -> Standard/S1).
//
// Every computed field is derived deterministically from the resource identity,
// so the same resource always reports the same values, across gets, patches,
// listKeys and a snapshot/restore. Only regenerateKey changes a key, to a random
// one that then stays.
package signalr

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/scope"
	"github.com/stackshy/cloudemu/v2/services/signalr/driver"
)

const (
	// stateSucceeded is the terminal provisioning state a synchronous ARM PUT
	// reaches immediately.
	stateSucceeded = "Succeeded"
	// hostNameSuffix is the fixed tail of every signalR hostname; real Azure
	// emits "<name>.service.signalr.net".
	hostNameSuffix = "service.signalr.net"
	// defaultPort is the public and server port real Azure reports (443).
	defaultPort = 443
	// defaultServerlessTimeout is the default serverless connection timeout in
	// seconds real Azure applies when the client sends none.
	defaultServerlessTimeout = 30
	// publicNetworkAccessEnabled is the default public-network-access value.
	publicNetworkAccessEnabled = "Enabled"
	// firstOctet anchors the synthetic external IP in an Azure-looking range.
	firstOctet = 20
	// octetMod keeps a synthetic octet in the 1..254 range.
	octetMod = 254
)

// Mock is the in-memory backend for signalR resources.
type Mock struct {
	containers.Reporter

	mu    sync.RWMutex
	store *memstore.Store[*driver.SignalR]

	// tenantID is the single AAD tenant this estate belongs to; every
	// system-assigned identity reports it. Deterministic, so it survives a
	// restart without being persisted.
	tenantID string

	writes *memstore.Counter // of the whole state, for Generation
}

// New creates an empty signalR mock.
func New(_ *config.Options) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes:   writes,
		store:    memstore.New[*driver.SignalR](counted),
		tenantID: idgen.SyntheticGUID("cloudemu/azure/tenant"),
	}
}

// key is the case-insensitive store key for a resource.
func key(sub, rg, name string) string {
	return strings.ToLower(idgen.AzureID(sub, rg, driver.ProviderNamespace, driver.ResourceType, name))
}

// CreateOrUpdate creates a new signalR resource or updates an existing one. The
// computed fields (hostName, externalIP, ports, keys, identity ids) are minted
// once at create and preserved across updates, so they stay stable. Location is
// immutable in real Azure: updating an existing resource with a different
// location returns a FailedPrecondition error with reason
// InvalidResourceLocation, while keeping the stored spelling when the same
// location is sent in another casing. It returns the stored resource and
// whether it was newly created.
func (m *Mock) CreateOrUpdate(_ context.Context, sub, rg, name string, in *driver.Input) (driver.SignalR, bool, error) {
	if err := validate(sub, rg, name, in); err != nil {
		return driver.SignalR{}, false, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	k := key(sub, rg, name)

	existing, existed := m.store.Get(k)
	created := !existed

	s := driver.SignalR{Subscription: sub, ResourceGroup: rg, Name: name, Location: in.Location}
	if existed {
		if !sameLocation(existing.Location, in.Location) {
			return driver.SignalR{}, false, cerrors.NewReasonf(
				cerrors.FailedPrecondition,
				driver.ReasonInvalidResourceLocation,
				"The provided location '%s' is not the same as the existing resource location '%s'.",
				in.Location, existing.Location,
			)
		}

		s = *existing
	} else {
		mintComputed(&s, sub, rg, name)
	}

	applyInput(&s, in)
	s.Identity = m.resolveIdentity(in.Identity, sub, rg, name)

	m.store.Set(k, &s)

	return clone(&s), created, nil
}

// Get returns the resource, or a NotFound error.
func (m *Mock) Get(_ context.Context, sub, rg, name string) (driver.SignalR, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	s, ok := m.store.Get(key(sub, rg, name))
	if !ok {
		return driver.SignalR{}, cerrors.Newf(cerrors.NotFound, "signalR %q not found", name)
	}

	return clone(s), nil
}

// Restart checks that the resource exists. The emulator runs no workloads, so
// there is nothing to change in the stored resource.
func (m *Mock) Restart(ctx context.Context, sub, rg, name string) error {
	_, err := m.Get(ctx, sub, rg, name)
	return err
}

// RegenerateKey replaces the Primary or the Secondary access key of an existing
// resource and leaves the other one as it is. Azure does not document what Salt
// does to the keys; here it replaces both.
//
//cloudemu:operation arm
func (m *Mock) RegenerateKey(_ context.Context, sub, rg, name, keyType string) (driver.SignalR, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	k := key(sub, rg, name)

	existing, ok := m.store.Get(k)
	if !ok {
		return driver.SignalR{}, cerrors.Newf(cerrors.NotFound, "signalR %q not found", name)
	}

	s := *existing

	switch {
	case strings.EqualFold(keyType, driver.KeyTypePrimary):
		s.PrimaryKey = newRandomKey()
	case strings.EqualFold(keyType, driver.KeyTypeSecondary):
		s.SecondaryKey = newRandomKey()
	case strings.EqualFold(keyType, driver.KeyTypeSalt):
		s.PrimaryKey = newRandomKey()
		s.SecondaryKey = newRandomKey()
	default:
		return driver.SignalR{}, cerrors.Newf(cerrors.InvalidArgument,
			"invalid keyType %q: must be Primary, Secondary or Salt", keyType)
	}

	m.store.Set(k, &s)

	return clone(&s), nil
}

// Delete removes the resource, reporting whether it existed.
func (m *Mock) Delete(ctx context.Context, sub, rg, name string) (_ bool, err error) {
	defer m.Extensions().Deleted(ctx, &err, sub, rg, "Microsoft.SignalRService/signalR", name)

	m.mu.Lock()
	defer m.mu.Unlock()

	return m.store.Delete(key(sub, rg, name)), nil
}

// ListByResourceGroup returns every resource in the group, sorted by name.
func (m *Mock) ListByResourceGroup(_ context.Context, sub, rg string) ([]driver.SignalR, error) {
	return m.filter(func(s *driver.SignalR) bool {
		return strings.EqualFold(s.Subscription, sub) && strings.EqualFold(s.ResourceGroup, rg)
	}), nil
}

// ListBySubscription returns every resource in the subscription, sorted by name.
func (m *Mock) ListBySubscription(_ context.Context, sub string) ([]driver.SignalR, error) {
	return m.filter(func(s *driver.SignalR) bool {
		return strings.EqualFold(s.Subscription, sub)
	}), nil
}

// DiscoverSignalR returns every stored resource, for the inventory walk.
func (m *Mock) DiscoverSignalR(_ context.Context) ([]driver.SignalR, error) {
	return m.filter(func(*driver.SignalR) bool { return true }), nil
}

// Purge deletes every signalR resource under sub/rg, so a
// resource-group delete cascades into its signalR resources.
func (m *Mock) Purge(_ context.Context, in scope.Scope) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	for k, s := range m.store.All() {
		if strings.EqualFold(s.Subscription, in.Subscription) && strings.EqualFold(s.ResourceGroup, in.ResourceGroup) {
			m.store.Delete(k)
		}
	}

	return nil
}

// filter returns the resources matching pred, sorted by name for a stable order.
func (m *Mock) filter(pred func(*driver.SignalR) bool) []driver.SignalR {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var out []driver.SignalR

	for _, s := range m.store.All() {
		if pred(s) {
			out = append(out, clone(s))
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out
}

// applyInput overlays the mutable request fields onto s, leaving the computed
// fields untouched. ServerlessTimeout defaults to 30 when the client sends none.
func applyInput(s *driver.SignalR, in *driver.Input) {
	s.Tags = maps.Clone(in.Tags)
	s.Kind = in.Kind
	s.Sku = resolveSku(in.Sku)
	s.Cors = cloneCors(in.Cors)
	s.Features = slices.Clone(in.Features)
	s.Upstream = slices.Clone(in.Upstream)
	s.DisableLocalAuth = clonePtrBool(in.DisableLocalAuth)
	s.DisableAadAuth = clonePtrBool(in.DisableAadAuth)
	s.TLSClientCertEnabled = clonePtrBool(in.TLSClientCertEnabled)

	s.PublicNetworkAccess = in.PublicNetworkAccess
	if s.PublicNetworkAccess == "" {
		s.PublicNetworkAccess = publicNetworkAccessEnabled
	}

	s.ServerlessTimeout = defaultServerlessTimeout
	if in.ServerlessTimeout != nil {
		s.ServerlessTimeout = *in.ServerlessTimeout
	}
}

// mintComputed fills the stable, service-minted fields once, at create.
func mintComputed(s *driver.SignalR, sub, rg, name string) {
	id := strings.ToLower(idgen.AzureID(sub, rg, driver.ProviderNamespace, driver.ResourceType, name))
	s.HostName = strings.ToLower(name) + "." + hostNameSuffix
	s.ExternalIP = syntheticIP(id)
	s.PublicPort = defaultPort
	s.ServerPort = defaultPort
	s.Version = driver.DefaultVersion
	s.ProvisioningState = stateSucceeded
	s.PrimaryKey = mintKey("primary/" + id)
	s.SecondaryKey = mintKey("secondary/" + id)
}

// resolveSku derives tier and size from the sku name so a read echoes the same
// fields real Azure computes. A nil sku resolves to nil.
func resolveSku(in *driver.Sku) *driver.Sku {
	if in == nil || in.Name == "" {
		return nil
	}

	out := &driver.Sku{Name: in.Name, Tier: in.Tier, Size: in.Size, Capacity: in.Capacity}
	if out.Capacity == 0 {
		out.Capacity = 1
	}

	if out.Tier == "" {
		out.Tier = tierFromName(in.Name)
	}

	if out.Size == "" {
		out.Size = sizeFromName(in.Name)
	}

	return out
}

// tierFromName maps a sku name onto its Azure tier (Standard_S1 -> Standard).
func tierFromName(name string) string {
	switch {
	case strings.HasPrefix(name, "Free"):
		return "Free"
	case strings.HasPrefix(name, "Premium"):
		return "Premium"
	default:
		return "Standard"
	}
}

// sizeFromName returns the sku name's size suffix (Standard_S1 -> S1).
func sizeFromName(name string) string {
	if i := strings.IndexByte(name, '_'); i >= 0 && i+1 < len(name) {
		return name[i+1:]
	}

	return name
}

// resolveIdentity normalizes an incoming managed identity, synthesizing the
// deterministic ids Azure mints on assignment. A nil or "None" identity resolves
// to nil.
func (m *Mock) resolveIdentity(in *driver.Identity, sub, rg, name string) *driver.Identity {
	if in == nil || in.Type == "" || strings.EqualFold(in.Type, "None") {
		return nil
	}

	out := &driver.Identity{Type: in.Type}

	if strings.Contains(strings.ToLower(in.Type), "systemassigned") {
		id := strings.ToLower(idgen.AzureID(sub, rg, driver.ProviderNamespace, driver.ResourceType, name))
		out.PrincipalID = idgen.SyntheticGUID("principal/" + id)
		out.TenantID = m.tenantID
	}

	if len(in.UserAssigned) > 0 {
		out.UserAssigned = make(map[string]driver.UserAssignedValue, len(in.UserAssigned))
		for id := range in.UserAssigned {
			out.UserAssigned[id] = driver.UserAssignedValue{
				PrincipalID: idgen.SyntheticGUID("ua-principal/" + strings.ToLower(id)),
				ClientID:    idgen.SyntheticGUID("ua-client/" + strings.ToLower(id)),
			}
		}
	}

	return out
}

// mintKey derives a stable 64-hex-character access key from a seed.
func mintKey(seed string) string {
	a := strings.ReplaceAll(idgen.SyntheticGUID(seed), "-", "")
	b := strings.ReplaceAll(idgen.SyntheticGUID(seed+"#2"), "-", "")

	return a + b
}

const accessKeyBytes = 32

// newRandomKey returns a new access key in the same form as mintKey.
func newRandomKey() string {
	raw := make([]byte, accessKeyBytes)
	_, _ = rand.Read(raw)

	return hex.EncodeToString(raw)
}

// syntheticIP derives a stable public-looking IPv4 from a resource id.
func syntheticIP(id string) string {
	g := strings.ReplaceAll(idgen.SyntheticGUID("ip/"+id), "-", "")

	return strconv.Itoa(firstOctet) + "." +
		octet(g[0:2]) + "." + octet(g[2:4]) + "." + octet(g[4:6])
}

// octet parses a hex byte pair into a decimal string in the 1..254 range.
func octet(hexPair string) string {
	v, err := strconv.ParseUint(hexPair, 16, 16)
	if err != nil {
		return "1"
	}

	return strconv.FormatUint(v%octetMod+1, 10)
}

// sameLocation compares two ARM location spellings, ignoring case and spaces
// (for example "East US" and "eastus").
func sameLocation(a, b string) bool {
	norm := func(l string) string { return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(l), " ", "")) }

	return norm(a) == norm(b)
}

// validate rejects a create/update with missing required fields.
func validate(sub, rg, name string, in *driver.Input) error {
	switch {
	case sub == "":
		return cerrors.New(cerrors.InvalidArgument, "subscription is required")
	case rg == "":
		return cerrors.New(cerrors.InvalidArgument, "resource group is required")
	case name == "":
		return cerrors.New(cerrors.InvalidArgument, "signalR name is required")
	case in.Location == "":
		return cerrors.New(cerrors.InvalidArgument, "location is required")
	default:
		return nil
	}
}

// clone deep-copies a stored resource so callers never alias the backing store.
func clone(s *driver.SignalR) driver.SignalR {
	out := *s
	out.Tags = maps.Clone(s.Tags)
	out.Sku = clonePtrSku(s.Sku)
	out.Cors = cloneCors(s.Cors)
	out.Features = slices.Clone(s.Features)
	out.Upstream = slices.Clone(s.Upstream)
	out.DisableLocalAuth = clonePtrBool(s.DisableLocalAuth)
	out.DisableAadAuth = clonePtrBool(s.DisableAadAuth)
	out.TLSClientCertEnabled = clonePtrBool(s.TLSClientCertEnabled)

	if s.Identity != nil {
		id := *s.Identity
		id.UserAssigned = maps.Clone(s.Identity.UserAssigned)
		out.Identity = &id
	}

	return out
}

func clonePtrSku(in *driver.Sku) *driver.Sku {
	if in == nil {
		return nil
	}

	out := *in

	return &out
}

func cloneCors(in *driver.Cors) *driver.Cors {
	if in == nil {
		return nil
	}

	return &driver.Cors{AllowedOrigins: slices.Clone(in.AllowedOrigins)}
}

func clonePtrBool(in *bool) *bool {
	if in == nil {
		return nil
	}

	v := *in

	return &v
}
