package appconfiguration

import (
	"context"
	"regexp"
	"sort"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/appconfiguration/driver"
)

// A deleted store of the Standard or Premium tier is kept, with its name, until
// it is recovered, purged or its retention ends:
// https://learn.microsoft.com/azure/azure-app-configuration/concept-soft-delete
const (
	deletedPrefix     = "deleted/"
	createModeRecover = "Recover"

	reasonAlreadyExists = "AlreadyExists"
	reasonInvalid       = "Invalid"
)

// storeName is the documented form of a store name: 5 to 50 alphanumerics and
// hyphens, with no hyphen at either end. Three hyphens in a row are refused too:
// https://learn.microsoft.com/azure/azure-resource-manager/management/resource-name-rules
var storeName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{3,48}[A-Za-z0-9]$`)

const nameRule = "A store name has 5 to 50 letters, numbers and hyphens, no hyphen at either end and no three hyphens in a row."

func validName(name string) bool {
	return storeName.MatchString(name) && !strings.Contains(name, "---")
}

func deletedKey(name string) string { return deletedPrefix + strings.ToLower(name) }

// isDeleted reports whether a stored record is a soft-deleted store.
func isDeleted(s *driver.ConfigurationStore) bool { return s.DeletionDate != "" }

// softDeletes reports whether the tier of a store keeps it after a delete.
func softDeletes(s *driver.ConfigurationStore) bool {
	return s.Sku != nil && (strings.EqualFold(s.Sku.Name, "standard") || strings.EqualFold(s.Sku.Name, "premium"))
}

// retention is the number of days a store is kept after a delete: none for a
// tier that has no soft delete. Terraform purges a deleted store when it is
// more than 0. A stored 0 comes from such a tier, so a store that moved to one
// with soft delete starts with the default.
func retention(s *driver.ConfigurationStore) *int {
	if !softDeletes(s) {
		return new(int)
	}

	days := orDefault(s.SoftDeleteRetentionInDays, defaultSoftDeleteRetentionInDays)
	if *days == 0 {
		*days = defaultSoftDeleteRetentionInDays
	}

	return days
}

// deleted returns the soft-deleted store of a name, dropping it when its
// retention has ended. The caller holds mu for writing.
func (m *Mock) deleted(name string) (*driver.ConfigurationStore, bool) {
	s, ok := m.store.Get(deletedKey(name))
	if !ok {
		return nil, false
	}

	if due, err := time.Parse(time.RFC3339, s.ScheduledPurgeDate); err == nil && !m.clock.Now().Before(due) {
		m.store.Delete(deletedKey(name))

		return nil, false
	}

	return s, true
}

// remove deletes the live store at k, keeping it as a deleted store when its
// tier does. The caller holds mu for writing.
func (m *Mock) remove(k string) bool {
	s, ok := m.store.Get(k)
	if !ok {
		return false
	}

	// A name has one deleted store. State saved by an older version can hold two
	// live stores with the same name; the one deleted first stays recoverable.
	if _, held := m.deleted(s.Name); softDeletes(s) && !held {
		kept := *s
		now := m.clock.Now().UTC()
		days := *retention(s)
		kept.DeletionDate = now.Format(time.RFC3339)
		kept.ScheduledPurgeDate = now.AddDate(0, 0, days).Format(time.RFC3339)
		m.store.Set(deletedKey(s.Name), &kept)
	}

	return m.store.Delete(k)
}

// live reports whether a store of any subscription has the name, which is part
// of its endpoint. The caller holds mu.
func (m *Mock) live(name string) bool {
	for _, s := range m.store.All() {
		if !isDeleted(s) && strings.EqualFold(s.Name, name) {
			return true
		}
	}

	return false
}

// writable checks a create against the stores that hold the name. It returns the
// deleted one when the request recovers it. The caller holds mu for writing.
func (m *Mock) writable(sub, rg, name string, in *driver.Input) (*driver.ConfigurationStore, error) {
	if !validName(name) {
		return nil, cerrors.New(cerrors.InvalidArgument, nameRule)
	}

	if m.live(name) {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "the name %q is already in use", name)
	}

	gone, held := m.deleted(name)
	recovering := strings.EqualFold(in.CreateMode, createModeRecover)

	switch {
	case !held && recovering:
		return nil, cerrors.Newf(cerrors.NotFound, "there is no deleted configuration store %q to recover", name)
	case !held:
		return nil, nil
	case !recovering:
		return nil, cerrors.Newf(cerrors.AlreadyExists,
			"the name %q is held by a deleted configuration store: recover or purge it first", name)
	case !strings.EqualFold(gone.Subscription, sub) || !strings.EqualFold(gone.ResourceGroup, rg) ||
		!sameLocation(gone.Location, in.Location):
		return nil, cerrors.Newf(cerrors.FailedPrecondition,
			"a deleted configuration store is recovered in its own resource group and location (%s, %s)",
			gone.ResourceGroup, gone.Location)
	}

	back := *gone
	back.DeletionDate, back.ScheduledPurgeDate = "", ""
	// Recovery does not bring managed identities back:
	// https://learn.microsoft.com/azure/azure-app-configuration/concept-soft-delete
	back.Identity = nil

	return &back, nil
}

func sameLocation(a, b string) bool {
	return strings.EqualFold(strings.ReplaceAll(a, " ", ""), strings.ReplaceAll(b, " ", ""))
}

// CheckName reports whether a new store can take a name. A name is taken by any
// store, live or deleted, of any subscription.
func (m *Mock) CheckName(_ context.Context, name string) (driver.NameAvailability, error) {
	if !validName(name) {
		return driver.NameAvailability{Reason: reasonInvalid, Message: nameRule}, nil
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if _, held := m.deleted(name); held || m.live(name) {
		return driver.NameAvailability{Reason: reasonAlreadyExists, Message: "The name " + name + " is already in use."}, nil
	}

	return driver.NameAvailability{Available: true}, nil
}

// ListDeleted returns the deleted stores of a subscription, sorted by name.
func (m *Mock) ListDeleted(_ context.Context, sub string) ([]driver.ConfigurationStore, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	var out []driver.ConfigurationStore

	for _, s := range m.store.All() {
		if !isDeleted(s) || !strings.EqualFold(s.Subscription, sub) {
			continue
		}

		if kept, ok := m.deleted(s.Name); ok {
			out = append(out, clone(kept))
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out, nil
}

// GetDeleted returns one deleted store, or NotFound.
func (m *Mock) GetDeleted(_ context.Context, sub, location, name string) (driver.ConfigurationStore, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	s, err := m.findDeleted(sub, location, name)
	if err != nil {
		return driver.ConfigurationStore{}, err
	}

	return clone(s), nil
}

// PurgeDeleted removes a deleted store for good, which frees its name. Purge
// protection refuses it.
func (m *Mock) PurgeDeleted(_ context.Context, sub, location, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	s, err := m.findDeleted(sub, location, name)
	if err != nil {
		return err
	}

	if s.EnablePurgeProtection != nil && *s.EnablePurgeProtection {
		return cerrors.Newf(cerrors.FailedPrecondition,
			"configuration store %q has purge protection and is purged only when its retention ends", name)
	}

	m.store.Delete(deletedKey(name))

	return nil
}

// findDeleted is deleted within a subscription and location. The caller holds
// mu for writing.
func (m *Mock) findDeleted(sub, location, name string) (*driver.ConfigurationStore, error) {
	s, ok := m.deleted(name)
	if !ok || !strings.EqualFold(s.Subscription, sub) || !sameLocation(s.Location, location) {
		return nil, cerrors.Newf(cerrors.NotFound, "deleted configuration store %q not found", name)
	}

	return s, nil
}
