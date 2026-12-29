package filestore

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/filestore/driver"
)

// instancesPath stands between a location and an instance id in a name.
const instancesPath = "/instances/"

// CreateInstance stores a READY instance with its create time and addresses.
//
//cloudemu:operation lro
func (m *Mock) CreateInstance(_ context.Context, cfg *driver.InstanceConfig) (*driver.Instance, error) {
	if err := checkConfig(cfg); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.instances[cfg.Name]; ok {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "instance %s already exists", cfg.Name)
	}

	inst := driver.Instance{
		Name:        cfg.Name,
		Description: cfg.Description,
		Tier:        cfg.Tier,
		State:       driver.StateReady,
		CreateTime:  m.clock.Now(),
		Labels:      cfg.Labels,
		FileShares:  cfg.FileShares,
		Networks:    cfg.Networks,
		Etag:        cfg.Etag,
		KMSKeyName:  cfg.KMSKeyName,
	}.Clone()

	defaultShares(inst.FileShares)
	defaultNetworks(inst.Networks)
	m.assignIPs(&inst)
	m.instances[inst.Name] = &inst

	out := inst.Clone()

	return &out, nil
}

// GetInstance returns the named instance.
func (m *Mock) GetInstance(_ context.Context, name string) (*driver.Instance, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	inst, err := m.instance(name)
	if err != nil {
		return nil, err
	}

	out := inst.Clone()

	return &out, nil
}

// ListInstances returns the instances of parent by name.
func (m *Mock) ListInstances(_ context.Context, parent string) ([]driver.Instance, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := make([]driver.Instance, 0)

	for name, inst := range m.instances {
		if strings.HasPrefix(name, parent+instancesPath) {
			out = append(out, inst.Clone())
		}
	}

	slices.SortFunc(out, func(a, b driver.Instance) int { return cmp.Compare(a.Name, b.Name) })

	return out, nil
}

// UpdateInstance applies the masked fields of patch to the named instance.
//
//cloudemu:operation lro
func (m *Mock) UpdateInstance(_ context.Context, name string, patch *driver.InstancePatch) (*driver.Instance, error) {
	if err := checkShares(patch.FileShares); err != nil {
		return nil, err
	}

	return m.change(name, func(inst *driver.Instance) error {
		if patch.SetDescription {
			inst.Description = patch.Description
		}

		if patch.SetLabels {
			inst.Labels = maps.Clone(patch.Labels)
		}

		if patch.SetFileShares {
			inst.FileShares = driver.Instance{FileShares: patch.FileShares}.Clone().FileShares
			defaultShares(inst.FileShares)
		}

		return nil
	})
}

// RestoreInstance records the backup as the source of the file share.
//
//cloudemu:operation lro
func (m *Mock) RestoreInstance(_ context.Context, cfg driver.RestoreConfig) (*driver.Instance, error) {
	if cfg.SourceBackup == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "source_backup is required")
	}

	return m.change(cfg.Name, func(inst *driver.Instance) error {
		i := slices.IndexFunc(inst.FileShares, func(fs driver.FileShare) bool { return fs.Name == cfg.FileShare })
		if i < 0 {
			return cerrors.Newf(cerrors.InvalidArgument, "instance %s has no file share %q", cfg.Name, cfg.FileShare)
		}

		inst.FileShares[i].SourceBackup = cfg.SourceBackup

		return nil
	})
}

// DeleteInstance removes the named instance.
//
//cloudemu:operation lro
func (m *Mock) DeleteInstance(_ context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, err := m.instance(name); err != nil {
		return err
	}

	delete(m.instances, name)

	return nil
}

// change stores a copy of the named instance after fn changed it, and nothing
// when fn fails.
func (m *Mock) change(name string, fn func(*driver.Instance) error) (*driver.Instance, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	inst, err := m.instance(name)
	if err != nil {
		return nil, err
	}

	next := inst.Clone()
	if err := fn(&next); err != nil {
		return nil, err
	}

	m.instances[name] = &next

	out := next.Clone()

	return &out, nil
}

// instance returns the stored instance. Callers hold m.mu.
func (m *Mock) instance(name string) (*driver.Instance, error) {
	inst, ok := m.instances[name]
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "instance %s not found", name)
	}

	return inst, nil
}

func checkConfig(cfg *driver.InstanceConfig) error {
	parent, id, ok := strings.Cut(cfg.Name, instancesPath)
	if ok && id == "" {
		return cerrors.New(cerrors.InvalidArgument, "instanceId query parameter is required")
	}

	if err := checkShares(cfg.FileShares); err != nil {
		return err
	}

	if err := checkNetworks(cfg.Networks); err != nil {
		return err
	}

	if !ok || parent == "" {
		return cerrors.Newf(cerrors.InvalidArgument, "instance name %q is not projects/{p}/locations/{l}/instances/{i}", cfg.Name)
	}

	switch cfg.Tier {
	case driver.TierStandard, driver.TierPremium, driver.TierBasicHDD, driver.TierBasicSSD,
		driver.TierHighScaleSSD, driver.TierEnterprise, driver.TierZonal, driver.TierRegional:
		return nil
	default:
		return cerrors.New(cerrors.InvalidArgument, "tier is required and must be a valid Tier")
	}
}

func defaultShares(shares []driver.FileShare) {
	for i := range shares {
		for j := range shares[i].NFSExportOptions {
			o := &shares[i].NFSExportOptions[j]
			o.AccessMode = cmp.Or(o.AccessMode, driver.DefaultAccessMode)
			o.SquashMode = cmp.Or(o.SquashMode, driver.DefaultSquashMode)
		}
	}
}

func defaultNetworks(networks []driver.Network) {
	for i := range networks {
		n := &networks[i]
		n.ConnectMode = cmp.Or(n.ConnectMode, driver.DefaultConnectMode)

		if len(n.Modes) == 0 {
			n.Modes = []string{driver.DefaultAddressMode}
		}
	}
}
