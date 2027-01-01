package databricks

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
)

var _ driver.SQLWarehouses = (*Mock)(nil)

// What a warehouse gets for a setting its create request leaves out.
const (
	defaultAutoStopMins = 120
	defaultClusterSize  = "X-Small"
	defaultNumClusters  = 1
	maxWarehouseName    = 100
)

// isClusterSize reports whether size is a size the Warehouses API offers.
func isClusterSize(size string) bool {
	switch size {
	case "2X-Small", defaultClusterSize, "Small", "Medium", "Large",
		"X-Large", "2X-Large", "3X-Large", "4X-Large", "5X-Large":
		return true
	default:
		return false
	}
}

// checkWarehouse checks the name and size a create or edit asks for. id is the
// warehouse being edited, empty on create. An empty field is not checked.
func (m *Mock) checkWarehouse(ws workspaceKey, id string, e *driver.SQLWarehouseEdit) error {
	if e.ClusterSize != "" && !isClusterSize(e.ClusterSize) {
		return errors.Newf(errors.InvalidArgument, "%s is not a valid cluster_size", e.ClusterSize)
	}

	if len([]rune(e.Name)) > maxWarehouseName {
		return errors.Newf(errors.InvalidArgument, "name must be at most %d characters", maxWarehouseName)
	}

	if e.Name == "" {
		return nil
	}

	taken := false

	rangeWorkspace(m.warehouses, ws, func(_ string, w sqlWarehouse) {
		taken = taken || (w.Name == e.Name && w.ID != id)
	})

	if taken {
		return errors.Newf(errors.AlreadyExists, "a warehouse named %s already exists", e.Name)
	}

	return nil
}

type sqlWarehouse struct {
	driver.SQLWarehouse
}

// CreateSQLWarehouse creates a warehouse. It runs at once: clients poll it
// until it does.
func (m *Mock) CreateSQLWarehouse(
	_ context.Context, workspaceID string, cfg *driver.SQLWarehouseConfig,
) (*driver.SQLWarehouse, error) {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	defer done()

	if strings.TrimSpace(cfg.Name) == "" {
		return nil, errors.New(errors.InvalidArgument, "name is required")
	}

	m.warehouseNameMu.Lock()
	defer m.warehouseNameMu.Unlock()

	if err := m.checkWarehouse(ws, "", &cfg.SQLWarehouseEdit); err != nil {
		return nil, err
	}

	w := sqlWarehouse{driver.SQLWarehouse{
		ID:                      strconv.FormatInt(m.warehouseSeq.Add(1), 10),
		Host:                    m.workspaceHost(ws),
		ClusterSize:             defaultClusterSize,
		State:                   driver.WarehouseRunning,
		AutoStopMins:            defaultAutoStopMins,
		MaxNumClusters:          defaultNumClusters,
		MinNumClusters:          defaultNumClusters,
		EnablePhoton:            cfg.EnablePhoton,
		EnableServerlessCompute: cfg.EnableServerlessCompute,
		CreatorName:             cfg.CreatorName,
		WarehouseType:           cfg.WarehouseType,
		SpotInstancePolicy:      cfg.SpotInstancePolicy,
	}}
	w.edit(&cfg.SQLWarehouseEdit)
	w.NumClusters = w.MinNumClusters
	m.warehouses.Set(ws.key(w.ID), w)

	return w.copy(), nil
}

// copy returns the warehouse as a caller may keep and change it.
func (w *sqlWarehouse) copy() *driver.SQLWarehouse {
	out := w.Clone()

	return &out.SQLWarehouse
}

func (w *sqlWarehouse) edit(e *driver.SQLWarehouseEdit) {
	w.Name = cmp.Or(e.Name, w.Name)
	w.ClusterSize = cmp.Or(e.ClusterSize, w.ClusterSize)
	w.MaxNumClusters = cmp.Or(e.MaxNumClusters, w.MaxNumClusters)
	w.MinNumClusters = cmp.Or(e.MinNumClusters, w.MinNumClusters)

	if e.AutoStopMins != nil {
		w.AutoStopMins = *e.AutoStopMins
	}

	if len(e.Tags) > 0 {
		w.Tags = copyMap(e.Tags)
	}
}

// GetSQLWarehouse returns a warehouse.
func (m *Mock) GetSQLWarehouse(_ context.Context, workspaceID, id string) (*driver.SQLWarehouse, error) {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	defer done()

	w, ok := m.warehouses.Get(ws.key(id))
	if !ok {
		return nil, errNoSuchWarehouse(id)
	}

	return w.copy(), nil
}

// ListSQLWarehouses lists the warehouses, oldest first.
func (m *Mock) ListSQLWarehouses(_ context.Context, workspaceID string) ([]driver.SQLWarehouse, error) {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	defer done()

	out := []driver.SQLWarehouse{}

	rangeWorkspace(m.warehouses, ws, func(_ string, w sqlWarehouse) { out = append(out, *w.copy()) })
	// Ids are a counter: the longer one is the newer one.
	slices.SortFunc(out, func(a, b driver.SQLWarehouse) int {
		return cmp.Or(cmp.Compare(len(a.ID), len(b.ID)), cmp.Compare(a.ID, b.ID))
	})

	return out, nil
}

// EditSQLWarehouse changes the settings that edit gives.
func (m *Mock) EditSQLWarehouse(_ context.Context, workspaceID, id string, edit driver.SQLWarehouseEdit) error {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return err
	}
	defer done()

	m.warehouseNameMu.Lock()
	defer m.warehouseNameMu.Unlock()

	cur, ok := m.warehouses.Get(ws.key(id))
	if !ok {
		return errNoSuchWarehouse(id)
	}

	// A warehouse keeps the name it has, even one another warehouse shares.
	check := edit
	if check.Name == cur.Name {
		check.Name = ""
	}

	if err = m.checkWarehouse(ws, id, &check); err != nil { //nolint:gocritic // := would shadow err
		return err
	}

	found, err := m.warehouses.Mutate(ws.key(id), func(w *sqlWarehouse) error {
		w.edit(&edit)

		return nil
	})
	if !found {
		return errNoSuchWarehouse(id)
	}

	return err
}

// StartSQLWarehouse makes a warehouse run at once.
func (m *Mock) StartSQLWarehouse(_ context.Context, workspaceID, id string) error {
	return m.changeWarehouse(workspaceID, id, func(w *sqlWarehouse) { w.State = driver.WarehouseRunning })
}

// StopSQLWarehouse stops a warehouse at once.
func (m *Mock) StopSQLWarehouse(_ context.Context, workspaceID, id string) error {
	return m.changeWarehouse(workspaceID, id, func(w *sqlWarehouse) { w.State = driver.WarehouseStopped })
}

func (m *Mock) changeWarehouse(workspaceID, id string, change func(*sqlWarehouse)) error {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return err
	}
	defer done()

	found, err := m.warehouses.Mutate(ws.key(id), func(w *sqlWarehouse) error {
		change(w)

		return nil
	})
	if !found {
		return errNoSuchWarehouse(id)
	}

	return err
}

// DeleteSQLWarehouse deletes a warehouse.
func (m *Mock) DeleteSQLWarehouse(_ context.Context, workspaceID, id string) error {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return err
	}
	defer done()

	if !m.warehouses.Delete(ws.key(id)) {
		return errNoSuchWarehouse(id)
	}

	return nil
}

func errNoSuchWarehouse(id string) error {
	return errors.Newf(errors.NotFound, "warehouse not found: %s", id)
}
