// Package spanner provides an in-memory mock of the Google Cloud Spanner admin
// control plane (spanner.googleapis.com/v1). It models instances, databases,
// backups, database roles, the built-in instance configurations and the
// long-running operations the mutating RPCs return. It is control-plane only:
// the SQL data plane, custom instance configs, backup schedules and instance
// partitions are out of scope.
package spanner

import (
	"context"
	"math"
	"strings"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idempotency"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
	spdriver "github.com/stackshy/cloudemu/v2/services/spanner/driver"
)

var _ spdriver.Spanner = (*Mock)(nil)

// Mock is the in-memory Spanner admin implementation. Stores are keyed by the
// resource's full GCP name (projects/{p}/instances/{i}[/databases/{d}]).
type Mock struct {
	mu sync.RWMutex

	instances *memstore.Store[spdriver.Instance]
	databases *memstore.Store[spdriver.Database]
	backups   *memstore.Store[spdriver.Backup]

	opts *config.Options
	// projectID finds the project a project number names.
	projectID func(number string) (string, bool)
	// ops holds the operations the mutating calls return.
	ops opdriver.Store
	// ddl runs the DDL updates of a database one at a time.
	ddl idempotency.Keys

	writes *memstore.Counter // of the whole state, for Generation
}

// New creates a new Spanner admin mock. The operations it returns are recorded
// in ops and read back from it.
func New(opts *config.Options, ops opdriver.Store) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes:    writes,
		instances: memstore.New[spdriver.Instance](counted),
		databases: memstore.New[spdriver.Database](counted),
		backups:   memstore.New[spdriver.Backup](counted),
		opts:      opts,
		ops:       ops,
	}
}

func copyLabels(src map[string]string) map[string]string {
	if len(src) == 0 {
		return nil
	}

	out := make(map[string]string, len(src))
	for k, v := range src {
		out[k] = v
	}

	return out
}

func cloneInstance(in *spdriver.Instance) spdriver.Instance {
	i := *in
	i.Labels = copyLabels(i.Labels)
	i.Autoscaling = cloneAutoscaling(i.Autoscaling)

	return i
}

// CreateInstance creates a Spanner instance, ready immediately.
func (m *Mock) CreateInstance(_ context.Context, cfg spdriver.CreateInstanceConfig) (*spdriver.Instance, *spdriver.Operation, error) {
	if strings.HasSuffix(cfg.Name, "/instances/") {
		return nil, nil, cerrors.New(cerrors.InvalidArgument, "instanceId is required")
	}

	if cfg.Config == "" {
		return nil, nil, cerrors.New(cerrors.InvalidArgument, "instance config is required")
	}

	project, _, _ := strings.Cut(cfg.Name, "/instances/")
	if !strings.HasPrefix(cfg.Config, project+"/") {
		cfg.Config = scope.ByProjectID(cfg.Config, m.projectID)
	}

	if err := checkInstanceName(cfg.Name, cfg.Config); err != nil {
		return nil, nil, err
	}

	// Under autoscaling the requested capacity is output only.
	if cfg.Autoscaling != nil {
		cfg.NodeCount, cfg.ProcessingUnits = 0, 0
	}

	nodes, units, err := capacity(cfg.NodeCount, cfg.ProcessingUnits)
	if err != nil {
		return nil, nil, err
	}

	edition, err := normalizeEdition(cfg.Edition)
	if err != nil {
		return nil, nil, err
	}

	inst, err := m.addInstance(&cfg, nodes, units, edition)
	if err != nil {
		return nil, nil, err
	}

	return m.recordInstance(inst, spdriver.OpCreateInstance)
}

// addInstance saves the instance of cfg with its checked capacity and edition.
func (m *Mock) addInstance(
	cfg *spdriver.CreateInstanceConfig, nodes, units int64, edition string,
) (*spdriver.Instance, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.instances.Has(cfg.Name) {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "instance %q already exists", cfg.Name)
	}

	now := m.opts.Clock.Now().UTC()

	inst := spdriver.Instance{
		Name:            cfg.Name,
		Config:          cfg.Config,
		DisplayName:     cfg.DisplayName,
		NodeCount:       nodes,
		ProcessingUnits: units,
		State:           spdriver.StateReady,
		Labels:          copyLabels(cfg.Labels),
		CreateTime:      now,
		UpdateTime:      now,

		Edition:                   edition,
		InstanceType:              orDefault(cfg.InstanceType, spdriver.InstanceTypeProvisioned),
		DefaultBackupScheduleType: cfg.DefaultBackupScheduleType,
		Autoscaling:               cloneAutoscaling(cfg.Autoscaling),
	}

	if err := m.checkDisplayName(cfg.Name, cfg.DisplayName); err != nil {
		return nil, err
	}

	if err := autoscale(&inst); err != nil {
		return nil, err
	}

	m.instances.Set(cfg.Name, inst)

	out := cloneInstance(&inst)

	return &out, nil
}

// GetInstance returns an instance by full name.
func (m *Mock) GetInstance(_ context.Context, name string) (*spdriver.Instance, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	inst, ok := m.instances.Get(name)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "instance %q not found", name)
	}

	out := cloneInstance(&inst)

	return &out, nil
}

// ListInstances returns every instance in a project.
func (m *Mock) ListInstances(_ context.Context, project string) ([]spdriver.Instance, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	prefix := "projects/" + project + "/instances/"
	all := m.instances.SortedValues()
	out := make([]spdriver.Instance, 0, len(all))

	for i := range all {
		if strings.HasPrefix(all[i].Name, prefix) {
			out = append(out, cloneInstance(&all[i]))
		}
	}

	return out, nil
}

// UpdateInstance applies a masked update to an instance and returns the LRO.
func (m *Mock) UpdateInstance(
	_ context.Context, name string, cfg spdriver.UpdateInstanceConfig,
) (*spdriver.Instance, *spdriver.Operation, error) {
	inst, err := m.updateInstance(name, &cfg)
	if err != nil {
		return nil, nil, err
	}

	return m.recordInstance(inst, spdriver.OpUpdateInstance)
}

// recordInstance returns inst with the operation that left it so.
func (m *Mock) recordInstance(inst *spdriver.Instance, opType string) (*spdriver.Instance, *spdriver.Operation, error) {
	op, err := m.record(&spdriver.Operation{Type: opType, TargetName: inst.Name, Instance: inst}, "")
	if err != nil {
		return nil, nil, err
	}

	return inst, op, nil
}

// updateInstance saves the masked update cfg of an instance.
func (m *Mock) updateInstance(name string, cfg *spdriver.UpdateInstanceConfig) (*spdriver.Instance, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	inst, ok := m.instances.Get(name)
	if !ok {
		return nil, notFound("instance", name)
	}

	// With no mask (direct driver callers) every non-zero field is written.
	mask := cfg.FieldMask
	if len(mask) == 0 {
		mask = presentFields(cfg)
	}

	if err := applyInstanceUpdate(&inst, cfg, mask); err != nil {
		return nil, err
	}

	if maskHas(mask, "displayname") {
		if err := m.checkDisplayName(name, inst.DisplayName); err != nil {
			return nil, err
		}
	}

	inst.UpdateTime = m.opts.Clock.Now().UTC()
	m.instances.Set(name, inst)

	out := cloneInstance(&inst)

	return &out, nil
}

func presentFields(cfg *spdriver.UpdateInstanceConfig) []string {
	var mask []string

	for field, set := range map[string]bool{
		"displayname":               cfg.DisplayName != "",
		"labels":                    cfg.Labels != nil,
		"nodecount":                 cfg.NodeCount != 0,
		"processingunits":           cfg.ProcessingUnits != 0,
		"edition":                   cfg.Edition != "",
		"defaultbackupscheduletype": cfg.DefaultBackupScheduleType != "",
		autoscalingMask:             cfg.Autoscaling != nil,
	} {
		if set {
			mask = append(mask, field)
		}
	}

	return mask
}

// applyInstanceUpdate writes the fields named in mask.
func applyInstanceUpdate(inst *spdriver.Instance, cfg *spdriver.UpdateInstanceConfig, mask []string) error {
	if maskHas(mask, "displayname") {
		inst.DisplayName = cfg.DisplayName
	}

	if maskHas(mask, "labels") {
		inst.Labels = copyLabels(cfg.Labels)
	}

	if maskHas(mask, "defaultbackupscheduletype") {
		inst.DefaultBackupScheduleType = cfg.DefaultBackupScheduleType
	}

	if maskHas(mask, "edition") {
		edition, err := normalizeEdition(cfg.Edition)
		if err != nil {
			return err
		}

		inst.Edition = edition
	}

	if err := applyAutoscalingUpdate(inst, cfg.Autoscaling, mask); err != nil {
		return err
	}

	if inst.Autoscaling == nil {
		return applyCapacityUpdate(inst, cfg, mask)
	}

	return autoscale(inst)
}

// applyCapacityUpdate reads only the capacity fields the mask names. The
// Terraform provider sends both nodeCount and processingUnits in the body, one of
// them stale, and masks the one that changed.
func applyCapacityUpdate(inst *spdriver.Instance, cfg *spdriver.UpdateInstanceConfig, mask []string) error {
	var nodes, units int64

	byNodes, byUnits := maskHas(mask, "nodecount"), maskHas(mask, "processingunits")
	if !byNodes && !byUnits {
		return nil
	}

	if byNodes {
		nodes = cfg.NodeCount
	}

	if byUnits {
		units = cfg.ProcessingUnits
	}

	if nodes == 0 && units == 0 {
		return cerrors.New(cerrors.InvalidArgument, "compute capacity must be greater than zero")
	}

	n, u, err := capacity(nodes, units)
	if err != nil {
		return err
	}

	inst.NodeCount, inst.ProcessingUnits = n, u

	return nil
}

// capacity validates a requested node count or processing unit count and derives
// the other one. Both zero stays zero.
func capacity(nodes, units int64) (nodeCount, processingUnits int64, err error) {
	const perNode = spdriver.ProcessingUnitsPerNode

	invalid := func(msg string) (int64, int64, error) {
		return 0, 0, cerrors.New(cerrors.InvalidArgument, msg)
	}

	switch {
	case nodes < 0 || units < 0 || nodes > math.MaxInt64/perNode:
		return invalid("node_count and processing_units are out of range")
	case nodes > 0 && units > 0 && units != nodes*perNode:
		return invalid("only one of node_count or processing_units may be set")
	case nodes > 0:
		return nodes, nodes * perNode, nil
	case units > 0 && !validUnits(units):
		return invalid("processing_units must be a multiple of 100 below 1000 and a multiple of 1000 above")
	default:
		return units / perNode, units, nil
	}
}

// validUnits reports whether units is a multiple of 100 below one node, or a
// whole number of nodes.
func validUnits(units int64) bool {
	const step, perNode = 100, spdriver.ProcessingUnitsPerNode

	if units > perNode {
		return units%perNode == 0
	}

	return units%step == 0
}

func normalizeEdition(edition string) (string, error) {
	switch edition {
	case "", "EDITION_UNSPECIFIED":
		return spdriver.EditionStandard, nil
	case spdriver.EditionStandard, spdriver.EditionEnterprise, spdriver.EditionEnterprisePlus:
		return edition, nil
	default:
		return "", cerrors.Newf(cerrors.InvalidArgument, "invalid edition %q", edition)
	}
}

func notFound(kind, name string) error {
	return cerrors.Newf(cerrors.NotFound, "%s %q not found", kind, name)
}

func maskHas(mask []string, field string) bool {
	for _, p := range mask {
		if p == field {
			return true
		}
	}

	return false
}

// checkDeletable reports what blocks deleting the instance. The caller holds
// the lock.
func (m *Mock) checkDeletable(name, prefix string) error {
	for _, k := range m.backups.Keys() {
		if strings.HasPrefix(k, prefix) {
			return cerrors.Newf(cerrors.FailedPrecondition, "cannot delete instance %q: it still has backups", name)
		}
	}

	for _, k := range m.databases.Keys() {
		if db, ok := m.databases.Get(k); ok && strings.HasPrefix(k, prefix) && db.EnableDropProtection {
			return cerrors.Newf(cerrors.FailedPrecondition,
				"cannot delete instance %q: database %q has drop protection enabled", name, k)
		}
	}

	return nil
}

// DeleteInstance removes an instance with its databases and operations. Backups
// and drop-protected databases block it.
func (m *Mock) DeleteInstance(ctx context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.instances.Has(name) {
		return notFound("instance", name)
	}

	prefix := name + "/"
	if err := m.checkDeletable(name, prefix); err != nil {
		return err
	}

	if err := operations.DeleteUnder(ctx, m.ops, spdriver.OperationService, name); err != nil {
		return err
	}

	for _, k := range m.databases.Keys() {
		if strings.HasPrefix(k, prefix) {
			m.databases.Delete(k)
		}
	}

	m.instances.Delete(name)

	return nil
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}

	return v
}

func lastSegment(name string) string {
	if i := strings.LastIndex(name, "/"); i >= 0 {
		return name[i+1:]
	}

	return name
}
