package vpc

import (
	"context"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// CreateManagedPrefixList creates a customer-managed prefix list.
func (m *Mock) CreateManagedPrefixList(_ context.Context, cfg driver.PrefixListConfig) (*driver.PrefixList, error) {
	if cfg.Name == "" {
		return nil, errors.New(errors.InvalidArgument, "prefix list name is required")
	}

	if cfg.MaxEntries <= 0 {
		return nil, errors.New(errors.InvalidArgument, "maxEntries must be greater than zero")
	}

	if len(cfg.Entries) > cfg.MaxEntries {
		return nil, errors.Newf(errors.InvalidArgument,
			"prefix list has %d entries, exceeding maxEntries %d", len(cfg.Entries), cfg.MaxEntries)
	}

	pl := &driver.PrefixList{
		ID:            idgen.GenerateID("pl-"),
		Name:          cfg.Name,
		AddressFamily: orDefaultStr(cfg.AddressFamily, "IPv4"),
		MaxEntries:    cfg.MaxEntries,
		State:         "create-complete",
		Version:       1,
		Entries:       cloneEntries(cfg.Entries),
		Tags:          copyTags(cfg.Tags),
	}
	m.prefixLists.Set(pl.ID, pl)

	out := *pl.Clone()

	return &out, nil
}

// DeleteManagedPrefixList deletes a managed prefix list.
func (m *Mock) DeleteManagedPrefixList(_ context.Context, id string) (*driver.PrefixList, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	pl, ok := m.prefixLists.Get(id)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "prefix list %q not found", id)
	}

	m.prefixLists.Delete(id)

	out := *pl.Clone()
	out.State = stateDeleteComplete

	return &out, nil
}

// DescribeManagedPrefixLists returns prefix lists matching ids.
func (m *Mock) DescribeManagedPrefixLists(_ context.Context, ids []string) ([]driver.PrefixList, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return describeResources(m.prefixLists, ids, clonePrefixList), nil
}

// GetManagedPrefixListEntries returns the entries of a prefix list.
func (m *Mock) GetManagedPrefixListEntries(_ context.Context, id string) ([]driver.PrefixListEntry, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	pl, ok := m.prefixLists.Get(id)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "prefix list %q not found", id)
	}

	return cloneEntries(pl.Entries), nil
}

func cloneEntries(in []driver.PrefixListEntry) []driver.PrefixListEntry {
	if len(in) == 0 {
		return nil
	}

	return append([]driver.PrefixListEntry(nil), in...)
}

// ModifyManagedPrefixList adds and/or removes entries, bumping the version.
//
//nolint:gocritic // slices match the driver signature.
func (m *Mock) ModifyManagedPrefixList(
	_ context.Context, id string, addEntries []driver.PrefixListEntry, removeCIDRs []string,
) (*driver.PrefixList, error) {
	out, err := m.modifyPrefixList(id, nil, addEntries, removeCIDRs)
	if errors.IsNotFound(err) {
		return nil, errors.Newf(errors.NotFound, "prefix list %q not found", id)
	}

	return out, err
}

var _ driver.PrefixListVersions = (*Mock)(nil)

// ModifyPrefixListVersion implements driver.PrefixListVersions.
//
//cloudemu:name ModifyManagedPrefixList
func (m *Mock) ModifyPrefixListVersion(
	_ context.Context, id string, version int, addEntries []driver.PrefixListEntry, removeCIDRs []string,
) (*driver.PrefixList, error) {
	return m.modifyPrefixList(id, &version, addEntries, removeCIDRs)
}

// modifyPrefixList changes a list. A version that is not nil must be the one the
// list has.
func (m *Mock) modifyPrefixList(
	id string, version *int, addEntries []driver.PrefixListEntry, removeCIDRs []string,
) (*driver.PrefixList, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	remove := make(map[string]bool, len(removeCIDRs))
	for _, c := range removeCIDRs {
		remove[c] = true
	}

	var out driver.PrefixList

	found, err := m.prefixLists.Mutate(id, func(p **driver.PrefixList) error {
		pl := *p
		if version != nil && pl.Version != *version {
			return errors.Newf(errors.FailedPrecondition,
				"prefix list %q has version %d, not the requested %d", id, pl.Version, *version)
		}

		kept := pl.Entries[:0:0]

		for _, e := range pl.Entries {
			if !remove[e.CIDR] {
				kept = append(kept, e)
			}
		}

		updated := append(kept, addEntries...)
		if len(updated) > pl.MaxEntries {
			return errors.Newf(errors.InvalidArgument,
				"prefix list would have %d entries, exceeding maxEntries %d", len(updated), pl.MaxEntries)
		}

		pl.Entries = updated
		pl.Version++
		out = *pl.Clone()

		return nil
	})
	if !found {
		return nil, errors.Newf(errors.NotFound, "managed prefix list %q not found", id)
	}

	if err != nil {
		return nil, err
	}

	return &out, nil
}

func clonePrefixList(x *driver.PrefixList) driver.PrefixList { return *x.Clone() }
