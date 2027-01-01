package compute

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

func cloneSettings(p *driver.GCPProjectSettings) *driver.GCPProjectSettings {
	cp := *p
	cp.Items = append([]driver.GCPMetadataItem(nil), p.Items...)

	if cp.NetworkTier == "" {
		cp.NetworkTier = driver.GCPNetworkTierPremium
	}

	return &cp
}

// GetProjectSettingsGCP returns the Compute settings of project. A project that
// was never written reports empty metadata and the PREMIUM tier.
func (m *Mock) GetProjectSettingsGCP(_ context.Context, project string) (*driver.GCPProjectSettings, error) {
	cur, ok := m.projectSettings.Get(project)
	if !ok {
		cur = &driver.GCPProjectSettings{}
	}

	return cloneSettings(cur), nil
}

// SetCommonInstanceMetadataGCP replaces the project's common instance metadata.
// fingerprint, when non-empty, must match the current one; a mismatch is a
// GCPReasonConditionNotMet.
//
//cloudemu:operation compute
func (m *Mock) SetCommonInstanceMetadataGCP(_ context.Context, project, fingerprint string, items []driver.GCPMetadataItem) error {
	var opErr error

	items = append([]driver.GCPMetadataItem(nil), items...)

	m.projectSettings.SetIfAbsent(project, &driver.GCPProjectSettings{})
	m.projectSettings.Update(project, func(cur *driver.GCPProjectSettings) *driver.GCPProjectSettings {
		if fingerprint != "" && !driver.SameGCPFingerprint(fingerprint, cur.Fingerprint()) {
			opErr = cerrors.NewReason(cerrors.FailedPrecondition, netdriver.GCPReasonConditionNotMet,
				"common instance metadata fingerprint does not match")
			return cur
		}

		next := cloneSettings(cur)
		next.Items = items
		next.Version++

		return next
	})

	return opErr
}

// SetDefaultNetworkTierGCP sets the project's default network tier (PREMIUM or
// STANDARD).
//
//cloudemu:operation compute
func (m *Mock) SetDefaultNetworkTierGCP(_ context.Context, project, tier string) error {
	if tier != driver.GCPNetworkTierPremium && tier != "STANDARD" {
		return cerrors.Newf(cerrors.InvalidArgument, "Invalid value for field 'networkTier': '%s'.", tier)
	}

	m.projectSettings.SetIfAbsent(project, &driver.GCPProjectSettings{})
	m.projectSettings.Update(project, func(cur *driver.GCPProjectSettings) *driver.GCPProjectSettings {
		next := cloneSettings(cur)
		next.NetworkTier = tier

		return next
	})

	return nil
}
