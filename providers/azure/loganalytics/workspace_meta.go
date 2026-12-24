package loganalytics

import (
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"sort"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
)

// Workspace retention bounds (Configure data retention): 30 to 730 days, and a
// fixed 7 days on the legacy Free tier.
const (
	minRetentionDays  = 30
	maxRetentionDays  = 730
	freeRetentionDays = 7
	skuFree           = "free"
	defaultSKUName    = "PerGB2018"
	accessEnabled     = "Enabled"
	noDailyQuota      = -1
)

// WorkspaceMeta holds the Azure-only ARM attributes of a workspace that the
// portable log group has no field for: the location supplied on create, the
// workspace GUID (customerId) Azure assigns, the pricing SKU and the writable
// settings azurerm reads back.
type WorkspaceMeta struct {
	Location   string            `json:"location,omitempty"`
	CustomerID string            `json:"customerId"`
	SKU        string            `json:"sku"`
	Settings   WorkspaceSettings `json:"settings"`
}

// WorkspaceSettings are the writable workspace properties: features, public
// network access, the CMK-for-query flag and the daily cap. Empty fields read
// back as the real defaults.
type WorkspaceSettings struct {
	Features        map[string]any `json:"features,omitempty"`
	IngestionAccess string         `json:"ingestionAccess,omitempty"`
	QueryAccess     string         `json:"queryAccess,omitempty"`
	ForceCmk        *bool          `json:"forceCmk,omitempty"`
	DailyQuotaGb    *float64       `json:"dailyQuotaGb,omitempty"`
}

// EffectiveFeatures returns properties.features: what the caller sent over the
// real defaults. azurerm polls a new workspace until
// enableLogAccessUsingOnlyResourcePermissions is present.
func (s *WorkspaceSettings) EffectiveFeatures() map[string]any {
	out := map[string]any{
		"enableLogAccessUsingOnlyResourcePermissions": true,
		"legacy":        0,
		"searchVersion": 1,
	}

	maps.Copy(out, s.Features)

	return out
}

// DailyQuota returns the daily cap in GB, -1 when uncapped.
func (s *WorkspaceSettings) DailyQuota() float64 {
	if s.DailyQuotaGb != nil {
		return *s.DailyQuotaGb
	}

	return noDailyQuota
}

// Access returns v, or Enabled when unset.
func Access(v string) string {
	if v == "" {
		return accessEnabled
	}

	return v
}

// ChildResource is a stored workspace child (savedSearch, table, dataExport).
type ChildResource struct {
	Workspace  string         `json:"workspace"`
	Kind       string         `json:"kind"`
	Name       string         `json:"name"`
	Etag       string         `json:"etag,omitempty"`
	Properties map[string]any `json:"properties,omitempty"`
}

// ARMState holds the workspace ARM metadata and child resources, keyed by the
// workspace key the wire layer builds (subscription/resourceGroup/name).
type ARMState struct {
	meta     *memstore.Store[*WorkspaceMeta]
	children *memstore.Store[*ChildResource]
}

// NewARMState returns empty ARM state.
func NewARMState() *ARMState {
	return &ARMState{meta: memstore.New[*WorkspaceMeta](), children: memstore.New[*ChildResource]()}
}

// ARM returns the mock's persisted ARM state.
func (m *Mock) ARM() *ARMState {
	return m.arm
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

// UpsertMeta records a workspace's metadata on create/update. The customerId
// GUID is assigned once and kept across updates.
func (s *ARMState) UpsertMeta(key, resourceID, location, sku string, settings WorkspaceSettings) *WorkspaceMeta {
	meta := &WorkspaceMeta{CustomerID: workspaceGUID(resourceID)}

	if old, ok := s.meta.Get(key); ok {
		clone := *old
		meta = &clone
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
	s.meta.Set(key, meta)

	clone := *meta

	return &clone
}

// Meta returns a workspace's metadata, synthesizing defaults for one created
// through the portable logging API: a deterministic customerId, the default
// SKU, and no location.
func (s *ARMState) Meta(key, resourceID string) *WorkspaceMeta {
	if meta, ok := s.meta.Get(key); ok {
		clone := *meta

		return &clone
	}

	return &WorkspaceMeta{CustomerID: workspaceGUID(resourceID), SKU: defaultSKUName}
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

func childKey(workspace, kind, name string) string {
	return workspace + "|" + kind + "|" + name
}

// SetChild stores a workspace child.
func (s *ARMState) SetChild(res *ChildResource) {
	s.children.Set(childKey(res.Workspace, res.Kind, res.Name), res)
}

// Child returns a workspace child.
func (s *ARMState) Child(workspace, kind, name string) (*ChildResource, bool) {
	return s.children.Get(childKey(workspace, kind, name))
}

// DeleteChild removes a workspace child, reporting whether it existed.
func (s *ARMState) DeleteChild(workspace, kind, name string) bool {
	return s.children.Delete(childKey(workspace, kind, name))
}

// Children returns a workspace's children of one kind sorted by name.
func (s *ARMState) Children(workspace, kind string) []*ChildResource {
	prefix := workspace + "|" + kind + "|"

	var out []*ChildResource

	for k, c := range s.children.All() {
		if strings.HasPrefix(k, prefix) {
			out = append(out, c)
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out
}

// workspaceGUID derives a stable RFC-4122-shaped GUID from the workspace's ARM
// resource ID, so a client keying on customerId sees the same value on every
// read.
func workspaceGUID(seed string) string {
	sum := sha256.Sum256([]byte(seed))
	h := hex.EncodeToString(sum[:])

	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}
