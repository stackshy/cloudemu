package loganalytics

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/logging/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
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
)

// ARMState holds the workspace ARM metadata and child resources, keyed by the
// workspace's group key (subscription/resourceGroup/name).
type ARMState struct {
	meta     *memstore.Store[*driver.WorkspaceMeta]
	children *memstore.Store[*driver.ChildResource]
}

// NewARMState returns empty ARM state.
func NewARMState() *ARMState {
	return &ARMState{meta: memstore.New[*driver.WorkspaceMeta](), children: memstore.New[*driver.ChildResource]()}
}

// ValidateWorkspace checks a workspace's retention against its SKU. retention 0
// means unset.
func ValidateWorkspace(sku string, retention int) error {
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

// CreateOrUpdateWorkspace creates a workspace or updates the one of that name
// in the scope. The settings are replaced, as a PUT does; an empty location,
// SKU or tag map and a zero retention keep the stored value.
func (m *Mock) CreateOrUpdateWorkspace(ctx context.Context, cfg *driver.WorkspaceConfig) (*driver.Workspace, bool, error) {
	key := m.groupKey(cfg.Scope, cfg.Name)

	sku := cfg.SKU
	if sku == "" {
		sku = m.arm.SKU(key)
	}

	if err := ValidateWorkspace(sku, cfg.RetentionDays); err != nil {
		return nil, false, err
	}

	created := !m.groups.Has(key)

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
func (m *Mock) DeleteWorkspace(ctx context.Context, subscription, resourceGroup, name string) error {
	if err := m.DeleteLogGroupScoped(ctx, subscription, resourceGroup, name); err != nil {
		return err
	}

	m.arm.DeleteWorkspace(m.groupKey(scope.Scope{Subscription: subscription, ResourceGroup: resourceGroup}, name))

	return nil
}

// PurgeResourceGroup deletes every workspace of the resource group with its
// metadata and child resources. A log group without a scope, such as the
// FunctionAppLogs sink, belongs to no resource group and stays.
func (m *Mock) PurgeResourceGroup(ctx context.Context, subscription, resourceGroup string) error {
	infos, err := m.ListLogGroups(ctx, scope.Scope{})
	if err != nil {
		return err
	}

	var errs []error

	for i := range infos {
		sc := infos[i].Scope
		if !sc.InResourceGroup(subscription, resourceGroup) {
			continue
		}

		if err := m.DeleteWorkspace(ctx, sc.Subscription, sc.ResourceGroup, infos[i].Name); err != nil && !cerrors.IsNotFound(err) {
			errs = append(errs, err)
		}
	}

	return errors.Join(errs...)
}

// UpsertMeta records a workspace's metadata on create/update. The customerId
// GUID is assigned once and kept across updates.
func (s *ARMState) UpsertMeta(key, resourceID, location, sku string, settings driver.WorkspaceSettings) *driver.WorkspaceMeta {
	meta := &driver.WorkspaceMeta{CustomerID: workspaceGUID(resourceID)}

	if old, ok := s.meta.Get(key); ok {
		meta = cloneMeta(old)
	}

	if location != "" {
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

// cloneMeta returns a copy that shares no map with meta.
func cloneMeta(meta *driver.WorkspaceMeta) *driver.WorkspaceMeta {
	out := *meta
	out.Settings.Features, _ = memstore.CloneTree(meta.Settings.Features).(map[string]any)

	return &out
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
