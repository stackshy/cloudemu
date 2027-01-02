// Package sqlvirtualmachine provides an in-memory mock of Azure SQL virtual
// machines (Microsoft.SqlVirtualMachine/sqlVirtualMachines).
//
// A SQL virtual machine is a management overlay resource that Azure layers on
// top of an existing Microsoft.Compute virtual machine: its
// virtualMachineResourceId points at the compute VM, and its own lifecycle
// (registration with the SQL IaaS Agent extension, license type, storage /
// patching / backup configuration) is tracked independently of the VM. The two
// are distinct resources: deleting the SQL virtual machine deregisters SQL
// management but never touches the underlying compute VM.
//
// This mock owns only the SQL-virtual-machine records; the paired compute VM
// lives in the virtualmachines mock. virtualMachineResourceId is stored
// verbatim (its presence is required, but the referenced VM is not resolved),
// matching an emulator that records the link rather than enforcing it.
package sqlvirtualmachine

import (
	"context"
	"maps"
	"sort"
	"strings"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/scope"
	"github.com/stackshy/cloudemu/v2/services/sqlvirtualmachine/driver"
)

// Terminal provisioning state and documented property defaults. Real Azure
// reports a transient "Provisioning"/"Updating" then settles to "Succeeded"
// through an async operation; the emulator settles immediately so an SDK LRO
// poller completes on the first response. sqlImageSku / sqlManagement default to
// the values the real create API fills in when the caller omits them.
const (
	provisioningStateSucceeded = "Succeeded"
	defaultSQLImageSku         = "Unknown"
	defaultSQLManagement       = "Full"
)

// Documented sqlServerLicenseType and sqlManagement values.
//
//nolint:gochecknoglobals // static lookup table
var sqlServerLicenseTypes = []string{"PAYG", "AHUB", "DR"}

//nolint:gochecknoglobals // static lookup table
var sqlManagementModes = []string{"Full", "LightWeight", "NoAgent"}

// Mock is the in-memory backend for SQL virtual machines.
type Mock struct {
	containers.Reporter

	mu    sync.RWMutex
	store *memstore.Store[driver.Record]

	writes *memstore.Counter // of the whole state, for Generation
}

// New creates an empty SQL-virtual-machine mock.
func New(_ *config.Options) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{writes: writes, store: memstore.New[driver.Record](counted)}
}

// key is the case-insensitive store key for a record.
func key(sub, rg, name string) string {
	return strings.ToLower("/subscriptions/" + sub +
		"/resourceGroups/" + rg +
		"/providers/" + driver.ProviderNamespace +
		"/" + driver.ResourceType +
		"/" + name)
}

// CreateOrUpdate creates a new SQL virtual machine or replaces an existing one
// (ARM PUT is a full replace). virtualMachineResourceId is required, and
// sqlServerLicenseType and sqlManagement must be documented values when set
// (empty sqlManagement defaults to Full). The provisioning state settles to
// Succeeded immediately, and sqlImageSku defaults when omitted. It returns the
// stored record and whether it was newly created.
//
//cloudemu:operation arm
func (m *Mock) CreateOrUpdate(_ context.Context, sub, rg, name string, in *driver.Input) (driver.Record, bool, error) {
	if strings.TrimSpace(in.Properties.VirtualMachineResourceID) == "" {
		return driver.Record{}, false, cerrors.New(cerrors.InvalidArgument,
			"sqlVirtualMachine requires properties.virtualMachineResourceId")
	}

	props := in.Properties
	if err := validateEnums(&props); err != nil {
		return driver.Record{}, false, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	k := key(sub, rg, name)
	_, existed := m.store.Get(k)

	if props.SQLImageSku == "" {
		props.SQLImageSku = defaultSQLImageSku
	}

	if props.SQLManagement == "" {
		props.SQLManagement = defaultSQLManagement
	}

	props.ProvisioningState = provisioningStateSucceeded

	rec := driver.Record{
		Subscription:  sub,
		ResourceGroup: rg,
		Name:          name,
		Location:      in.Location,
		Tags:          maps.Clone(in.Tags),
		Properties:    props,
	}

	m.store.Set(k, rec)

	return rec, !existed, nil
}

// validateEnums canonicalizes the optional license type and management mode
// and refuses values Azure does not define.
func validateEnums(props *driver.Properties) error {
	license, err := canonicalEnum("sqlServerLicenseType", props.SQLServerLicenseType, sqlServerLicenseTypes)
	if err != nil {
		return err
	}

	props.SQLServerLicenseType = license

	management, err := canonicalEnum("sqlManagement", props.SQLManagement, sqlManagementModes)
	if err != nil {
		return err
	}

	props.SQLManagement = management

	return nil
}

// canonicalEnum returns the documented spelling of value, ignoring case. An
// empty value is accepted so the caller can apply its default.
func canonicalEnum(field, value string, allowed []string) (string, error) {
	if value == "" {
		return "", nil
	}

	for _, a := range allowed {
		if strings.EqualFold(value, a) {
			return a, nil
		}
	}

	return "", cerrors.Newf(cerrors.InvalidArgument,
		"The value '%s' of parameter '%s' is not valid. Supported values: %s.",
		value, field, strings.Join(allowed, ", "))
}

// Get returns the SQL virtual machine, or a NotFound error.
func (m *Mock) Get(_ context.Context, sub, rg, name string) (driver.Record, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	rec, ok := m.store.Get(key(sub, rg, name))
	if !ok {
		return driver.Record{}, cerrors.Newf(cerrors.NotFound, "sqlVirtualMachine %q not found", name)
	}

	return rec, nil
}

// UpdateTags replaces the record's tag set wholesale (ARM PATCH UpdateTags is a
// full replace, not a merge; a nil/empty map clears every tag) and leaves the
// properties untouched. Updating a missing record is a NotFound error.
//
//cloudemu:operation arm
func (m *Mock) UpdateTags(_ context.Context, sub, rg, name string, tags map[string]string) (driver.Record, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	k := key(sub, rg, name)

	rec, ok := m.store.Get(k)
	if !ok {
		return driver.Record{}, cerrors.Newf(cerrors.NotFound, "sqlVirtualMachine %q not found", name)
	}

	rec.Tags = maps.Clone(tags)
	m.store.Set(k, rec)

	return rec, nil
}

// Delete removes the SQL virtual machine, reporting whether it existed. The
// paired compute VM is a separate resource and is left untouched.
//
//cloudemu:operation arm
func (m *Mock) Delete(ctx context.Context, sub, rg, name string) (_ bool, err error) {
	defer m.Extensions().Deleted(ctx, &err, sub, rg, "Microsoft.SqlVirtualMachine/sqlVirtualMachines", name)

	m.mu.Lock()
	defer m.mu.Unlock()

	return m.store.Delete(key(sub, rg, name)), nil
}

// ListByResourceGroup returns every SQL virtual machine in the resource group,
// sorted by name.
func (m *Mock) ListByResourceGroup(_ context.Context, sub, rg string) ([]driver.Record, error) {
	return m.filter(func(r driver.Record) bool {
		return strings.EqualFold(r.Subscription, sub) && strings.EqualFold(r.ResourceGroup, rg)
	}), nil
}

// ListBySubscription returns every SQL virtual machine in the subscription,
// sorted by name.
func (m *Mock) ListBySubscription(_ context.Context, sub string) ([]driver.Record, error) {
	return m.filter(func(r driver.Record) bool {
		return strings.EqualFold(r.Subscription, sub)
	}), nil
}

// DiscoverSQLVirtualMachines returns every stored record, for the inventory walk.
func (m *Mock) DiscoverSQLVirtualMachines(_ context.Context) ([]driver.Record, error) {
	return m.filter(func(driver.Record) bool { return true }), nil
}

// Purge deletes every record under sub/rg, so a resource-group
// delete cascades into its SQL virtual machines.
func (m *Mock) Purge(_ context.Context, in scope.Scope) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	all := m.store.All()
	for k := range all {
		rec := all[k]
		if strings.EqualFold(rec.Subscription, in.Subscription) && strings.EqualFold(rec.ResourceGroup, in.ResourceGroup) {
			m.store.Delete(k)
		}
	}

	return nil
}

// filter returns the records matching pred, sorted by name for a stable order.
func (m *Mock) filter(pred func(driver.Record) bool) []driver.Record {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var out []driver.Record

	all := m.store.All()
	for k := range all {
		rec := all[k]
		if pred(rec) {
			out = append(out, rec)
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out
}
