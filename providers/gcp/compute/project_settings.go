package compute

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"hash/fnv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// NetworkTierPremium is the default network tier of a project.
const NetworkTierPremium = "PREMIUM"

// MetadataItem is one project-wide (common instance) metadata entry.
type MetadataItem struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// ProjectSettings is the per-project Compute state that is not tied to a
// resource: the common instance metadata and the default network tier.
// Version bumps on every metadata write so the fingerprint changes even when a
// write restores earlier content.
type ProjectSettings struct {
	Items       []MetadataItem `json:"items,omitempty"`
	Version     int64          `json:"version,omitempty"`
	NetworkTier string         `json:"networkTier,omitempty"`
}

// Fingerprint returns the optimistic-concurrency token of the common instance
// metadata.
func (p *ProjectSettings) Fingerprint() string {
	h := fnv.New64a()

	var ver [8]byte

	binary.BigEndian.PutUint64(ver[:], uint64(p.Version)) //nolint:gosec // version is never negative

	_, _ = h.Write(ver[:])

	for _, it := range p.Items {
		_, _ = h.Write([]byte(it.Key))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(it.Value))
		_, _ = h.Write([]byte{0})
	}

	var out [8]byte

	binary.BigEndian.PutUint64(out[:], h.Sum64())

	return base64.StdEncoding.EncodeToString(out[:])
}

func (p *ProjectSettings) clone() *ProjectSettings {
	cp := *p
	cp.Items = append([]MetadataItem(nil), p.Items...)

	if cp.NetworkTier == "" {
		cp.NetworkTier = NetworkTierPremium
	}

	return &cp
}

// SameFingerprint compares two fingerprints. The field is bytes on the wire and
// gcloud re-encodes it with the URL-safe base64 alphabet, which the API accepts.
func SameFingerprint(a, b string) bool {
	std := strings.NewReplacer("-", "+", "_", "/", "=", "")

	return std.Replace(a) == std.Replace(b)
}

// GetProjectSettingsGCP returns the Compute settings of project. A project that
// was never written reports empty metadata and the PREMIUM tier. GCP-specific;
// reached via a type assertion from the GCE handler.
func (m *Mock) GetProjectSettingsGCP(project string) *ProjectSettings {
	cur, ok := m.projectSettings.Get(project)
	if !ok {
		cur = &ProjectSettings{}
	}

	return cur.clone()
}

// SetCommonInstanceMetadataGCP replaces the project's common instance metadata.
// fingerprint, when non-empty, must match the current one; a mismatch is a
// GCPReasonConditionNotMet. GCP-specific; reached via a type assertion from the GCE
// handler.
//
//cloudemu:operation compute
func (m *Mock) SetCommonInstanceMetadataGCP(_ context.Context, project, fingerprint string, items []MetadataItem) error {
	var opErr error

	items = append([]MetadataItem(nil), items...)

	m.projectSettings.SetIfAbsent(project, &ProjectSettings{})
	m.projectSettings.Update(project, func(cur *ProjectSettings) *ProjectSettings {
		if fingerprint != "" && !SameFingerprint(fingerprint, cur.Fingerprint()) {
			opErr = cerrors.NewReason(cerrors.FailedPrecondition, netdriver.GCPReasonConditionNotMet,
				"common instance metadata fingerprint does not match")
			return cur
		}

		next := cur.clone()
		next.Items = items
		next.Version++

		return next
	})

	return opErr
}

// SetDefaultNetworkTierGCP sets the project's default network tier (PREMIUM or
// STANDARD). GCP-specific; reached via a type assertion from the GCE handler.
//
//cloudemu:operation compute
func (m *Mock) SetDefaultNetworkTierGCP(_ context.Context, project, tier string) error {
	if tier != NetworkTierPremium && tier != "STANDARD" {
		return cerrors.Newf(cerrors.InvalidArgument, "Invalid value for field 'networkTier': '%s'.", tier)
	}

	m.projectSettings.SetIfAbsent(project, &ProjectSettings{})
	m.projectSettings.Update(project, func(cur *ProjectSettings) *ProjectSettings {
		next := cur.clone()
		next.NetworkTier = tier

		return next
	})

	return nil
}
