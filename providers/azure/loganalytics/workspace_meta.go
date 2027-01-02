package loganalytics

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"regexp"
	"strings"
	"sync"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/logging/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
	subsdriver "github.com/stackshy/cloudemu/v2/services/subscriptions/driver"
)

var _ driver.AzureLogging = (*Mock)(nil)

// Workspace retention bounds (Configure data retention): 30 to 730 days, and a
// fixed 7 days on the legacy Free tier.
const (
	minRetentionDays  = 30
	maxRetentionDays  = 730
	freeRetentionDays = 7
	skuFree           = "free"
	defaultSKUName    = "PerGB2018"
	minDailyQuotaGb   = -1
	accessEnabled     = "Enabled"
	accessDisabled    = "Disabled"
)

var (
	workspaceNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{2,61}[A-Za-z0-9]$`)

	// validSKUs holds the lowercased WorkspaceSkuNameEnum values from Workspaces.json (2025-02-01).
	validSKUs = map[string]bool{ //nolint:gochecknoglobals // static lookup table
		"free":                true,
		"standard":            true,
		"premium":             true,
		"pernode":             true,
		"pergb2018":           true,
		"standalone":          true,
		"capacityreservation": true,
		"lacluster":           true,
	}
)

// ARMState holds the workspace ARM metadata and child resources, keyed by the
// workspace's group key (subscription/resourceGroup/name).
type ARMState struct {
	meta     *memstore.Store[*driver.WorkspaceMeta]
	children *memstore.Store[*driver.ChildResource]
	// writeMu keeps the read and the write of a workspace's settings together.
	writeMu sync.Mutex
}

// NewARMState returns empty ARM state.
func NewARMState(opts ...memstore.Option) *ARMState {
	return &ARMState{meta: memstore.New[*driver.WorkspaceMeta](opts...), children: memstore.New[*driver.ChildResource](opts...)}
}

// ValidateWorkspace checks a workspace's SKU and its retention against that SKU.
// An empty SKU means unset; retention 0 means unset.
func ValidateWorkspace(sku string, retention int) error {
	if sku != "" && !validSKUs[strings.ToLower(sku)] {
		return cerrors.Newf(cerrors.InvalidArgument, "invalid SKU name %q", sku)
	}

	if retention == 0 {
		return nil
	}

	if strings.EqualFold(sku, skuFree) {
		if retention != freeRetentionDays {
			return cerrors.Newf(cerrors.InvalidArgument,
				"'RetentionInDays' value of %d is not valid for the Free pricing tier, which keeps data for %d days.",
				retention, freeRetentionDays)
		}

		return nil
	}

	if retention < minRetentionDays || retention > maxRetentionDays {
		return cerrors.Newf(cerrors.InvalidArgument,
			"'RetentionInDays' value of %d is not valid. Retention must be between %d and %d days.",
			retention, minRetentionDays, maxRetentionDays)
	}

	return nil
}

func validateWorkspaceName(name string) error {
	if !workspaceNameRe.MatchString(name) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"workspace name %q is not valid: must match %s", name, workspaceNameRe.String())
	}

	return nil
}

func validateWorkspaceSettings(settings driver.WorkspaceSettings) error {
	if settings.DailyQuotaGb != nil && *settings.DailyQuotaGb < minDailyQuotaGb {
		return cerrors.Newf(cerrors.InvalidArgument,
			"'workspaceCapping.dailyQuotaGb' value of %v is not valid: must be >= %d",
			*settings.DailyQuotaGb, minDailyQuotaGb)
	}

	if err := validateNetworkAccess("publicNetworkAccessForIngestion", settings.IngestionAccess); err != nil {
		return err
	}

	return validateNetworkAccess("publicNetworkAccessForQuery", settings.QueryAccess)
}

func validateNetworkAccess(field, value string) error {
	if value == "" || strings.EqualFold(value, accessEnabled) || strings.EqualFold(value, accessDisabled) {
		return nil
	}

	return cerrors.Newf(cerrors.InvalidArgument,
		"invalid %s %q: must be %s or %s", field, value, accessEnabled, accessDisabled)
}

func (m *Mock) validateWorkspaceLocation(key, name, location string, created bool) error {
	if created {
		if strings.TrimSpace(location) == "" {
			return cerrors.New(cerrors.InvalidArgument, "location is required")
		}

		return nil
	}

	if location == "" {
		return nil
	}

	if meta, ok := m.arm.meta.Get(key); ok && meta.Location != "" &&
		subsdriver.NormalizeLocation(meta.Location) != subsdriver.NormalizeLocation(location) {
		return cerrors.Newf(cerrors.FailedPrecondition,
			"cannot change location of existing workspace %q from %q to %q",
			name, meta.Location, location)
	}

	return nil
}

// CreateOrUpdateWorkspace creates a workspace or updates the one of that name
// in the scope. The settings are replaced, as a PUT does; an empty location,
// SKU or tag map and a zero retention keep the stored value on update.
func (m *Mock) CreateOrUpdateWorkspace(ctx context.Context, cfg *driver.WorkspaceConfig) (*driver.Workspace, bool, error) {
	if err := validateWorkspaceName(cfg.Name); err != nil {
		return nil, false, err
	}

	m.arm.writeMu.Lock()
	defer m.arm.writeMu.Unlock()

	key := m.groupKey(cfg.Scope, cfg.Name)
	created := !m.groups.Has(key)

	if err := m.validateWorkspaceLocation(key, cfg.Name, cfg.Location, created); err != nil {
		return nil, false, err
	}

	sku := cfg.SKU
	if sku == "" {
		sku = m.arm.SKU(key)
	}

	if err := ValidateWorkspace(sku, cfg.RetentionDays); err != nil {
		return nil, false, err
	}

	if err := validateWorkspaceSettings(cfg.Settings); err != nil {
		return nil, false, err
	}

	write := m.UpdateLogGroup
	if created {
		write = m.CreateLogGroup
	}

	info, err := write(ctx, cfg.LogGroupConfig)
	if err != nil {
		return nil, false, err
	}

	meta := m.arm.UpsertMeta(key, info.ResourceID, cfg.Location, cfg.SKU, cfg.Settings)

	return &driver.Workspace{LogGroupInfo: *info, Meta: *meta}, created, nil
}

// UpdateWorkspace changes an existing workspace, or returns NotFound. Only the
// fields cfg sets are changed. A workspace never moves, so a location is ignored.
func (m *Mock) UpdateWorkspace(ctx context.Context, cfg *driver.WorkspaceConfig) (*driver.Workspace, error) {
	m.arm.writeMu.Lock()
	defer m.arm.writeMu.Unlock()

	cur, err := m.GetWorkspace(ctx, cfg.Scope.Subscription, cfg.Scope.ResourceGroup, cfg.Name)
	if err != nil {
		return nil, err
	}

	if cfg.SKU != "" || cfg.RetentionDays != 0 {
		err = ValidateWorkspace(cmp.Or(cfg.SKU, cur.Meta.SKU), cmp.Or(cfg.RetentionDays, cur.RetentionDays))
		if err != nil {
			return nil, err
		}
	}

	if err := validateWorkspaceSettings(cfg.Settings); err != nil {
		return nil, err
	}

	info, err := m.UpdateLogGroup(ctx, cfg.LogGroupConfig)
	if err != nil {
		return nil, err
	}

	key := m.groupKey(cfg.Scope, cfg.Name)
	settings := mergeSettings(&cur.Meta.Settings, &cfg.Settings)
	meta := m.arm.UpsertMeta(key, info.ResourceID, "", cfg.SKU, settings)

	return &driver.Workspace{LogGroupInfo: *info, Meta: *meta}, nil
}

// mergeSettings lays the settings set in patch over old. Features are merged
// key by key.
func mergeSettings(old, patch *driver.WorkspaceSettings) driver.WorkspaceSettings {
	out := *old

	if len(patch.Features) > 0 {
		features := maps.Clone(old.Features)
		if features == nil {
			features = map[string]any{}
		}

		maps.Copy(features, patch.Features)
		out.Features = features
	}

	out.IngestionAccess = cmp.Or(patch.IngestionAccess, old.IngestionAccess)
	out.QueryAccess = cmp.Or(patch.QueryAccess, old.QueryAccess)
	out.ForceCmk = cmp.Or(patch.ForceCmk, old.ForceCmk)
	out.DailyQuotaGb = cmp.Or(patch.DailyQuotaGb, old.DailyQuotaGb)

	return out
}

// GetWorkspace returns the workspace of that name in the resource group, or
// NotFound.
func (m *Mock) GetWorkspace(ctx context.Context, subscription, resourceGroup, name string) (*driver.Workspace, error) {
	info, err := m.GetLogGroupScoped(ctx, subscription, resourceGroup, name)
	if err != nil {
		return nil, err
	}

	return m.withMeta(info), nil
}

// ListWorkspaces returns the workspaces in the scope, ordered by scope and name.
func (m *Mock) ListWorkspaces(ctx context.Context, filter scope.Scope) ([]driver.Workspace, error) {
	infos, err := m.ListLogGroups(ctx, filter)
	if err != nil {
		return nil, err
	}

	out := make([]driver.Workspace, len(infos))
	for i := range infos {
		out[i] = *m.withMeta(&infos[i])
	}

	return out, nil
}

// withMeta joins a log group with the ARM metadata of its workspace.
func (m *Mock) withMeta(info *driver.LogGroupInfo) *driver.Workspace {
	return &driver.Workspace{LogGroupInfo: *info, Meta: *m.arm.Meta(m.groupKey(info.Scope, info.Name), info.ResourceID)}
}

// DeleteWorkspace deletes a workspace with its metadata and child resources,
// or returns NotFound.
func (m *Mock) DeleteWorkspace(ctx context.Context, subscription, resourceGroup, name string) (err error) {
	// Deferred before the lock, so it runs after the unlock.
	defer m.Extensions().Deleted(ctx, &err, subscription, resourceGroup, "Microsoft.OperationalInsights/workspaces", name)

	m.arm.writeMu.Lock()
	defer m.arm.writeMu.Unlock()

	key := m.groupKey(scope.Scope{Subscription: subscription, ResourceGroup: resourceGroup}, name)
	if !m.groups.Delete(key) {
		return cerrors.Newf(cerrors.NotFound, "log group %q not found", name)
	}

	m.arm.DeleteWorkspace(key)

	return nil
}

// UpsertMeta records a workspace's metadata on create/update. The customerId
// GUID and location are assigned once and kept across updates.
func (s *ARMState) UpsertMeta(key, resourceID, location, sku string, settings driver.WorkspaceSettings) *driver.WorkspaceMeta {
	meta := &driver.WorkspaceMeta{CustomerID: workspaceGUID(resourceID)}

	if old, ok := s.meta.Get(key); ok {
		meta = cloneMeta(old)
	}

	if meta.Location == "" && location != "" {
		meta.Location = location
	}

	if sku != "" {
		meta.SKU = sku
	} else if meta.SKU == "" {
		meta.SKU = defaultSKUName
	}

	meta.Settings = settings
	s.meta.Set(key, cloneMeta(meta))

	return meta
}

// cloneMeta returns a copy that shares no map or pointer with meta.
func cloneMeta(meta *driver.WorkspaceMeta) *driver.WorkspaceMeta {
	out := *meta
	out.Settings.Features, _ = memstore.CloneTree(meta.Settings.Features).(map[string]any)
	out.Settings.ForceCmk = clonePtr(meta.Settings.ForceCmk)
	out.Settings.DailyQuotaGb = clonePtr(meta.Settings.DailyQuotaGb)

	return &out
}

func clonePtr[T any](p *T) *T {
	if p == nil {
		return nil
	}

	v := *p

	return &v
}

// Meta returns a workspace's metadata, synthesizing defaults for one created
// through the portable logging API: a deterministic customerId, the default
// SKU, and no location.
func (s *ARMState) Meta(key, resourceID string) *driver.WorkspaceMeta {
	if meta, ok := s.meta.Get(key); ok {
		return cloneMeta(meta)
	}

	return &driver.WorkspaceMeta{CustomerID: workspaceGUID(resourceID), SKU: defaultSKUName}
}

// SKU returns the stored SKU of a workspace, or "".
func (s *ARMState) SKU(key string) string {
	if meta, ok := s.meta.Get(key); ok {
		return meta.SKU
	}

	return ""
}

// DeleteWorkspace drops a workspace's metadata and children.
func (s *ARMState) DeleteWorkspace(key string) {
	s.meta.Delete(key)

	prefix := key + "|"

	for k := range s.children.All() {
		if strings.HasPrefix(k, prefix) {
			s.children.Delete(k)
		}
	}
}

// workspaceGUID derives a stable RFC-4122-shaped GUID from the workspace's ARM
// resource ID, so a client keying on customerId sees the same value on every
// read.
func workspaceGUID(seed string) string {
	sum := sha256.Sum256([]byte(seed))
	h := hex.EncodeToString(sum[:])

	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}
