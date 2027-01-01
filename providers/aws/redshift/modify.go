package redshift

import (
	"context"
	"slices"
	"strings"
	"unicode"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/settle"
	rdbdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

const (
	minPasswordLen = 8
	maxPasswordLen = 64
	// passwordForbidden are the printable characters a password cannot have.
	passwordForbidden = `'"\/@`
)

// validateMasterPassword applies the Redshift password rules: 8 to 64 printable
// ASCII characters without spaces, quotes, slashes or @, with at least one
// uppercase letter, one lowercase letter and one digit. An empty password was
// not given and is not checked.
func validateMasterPassword(password string) error {
	if password == "" {
		return nil
	}

	notAllowed := func(c rune) bool { return c <= ' ' || c > '~' || strings.ContainsRune(passwordForbidden, c) }

	if len(password) < minPasswordLen || len(password) > maxPasswordLen || strings.ContainsFunc(password, notAllowed) ||
		!strings.ContainsFunc(password, unicode.IsUpper) || !strings.ContainsFunc(password, unicode.IsLower) ||
		!strings.ContainsFunc(password, unicode.IsDigit) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"MasterUserPassword is not valid: use %d to %d printable ASCII characters except ' \" \\ / @ and space, "+
				"with at least one uppercase letter, one lowercase letter and one number", minPasswordLen, maxPasswordLen)
	}

	return nil
}

// validateModifyInput checks the parts of a ModifyCluster input that do not
// depend on the cluster.
func validateModifyInput(input *rdbdriver.ModifyInstanceInput) error {
	if err := validateTags(nil, input.Tags); err != nil {
		return err
	}

	if err := validateMasterPassword(input.MasterUserPassword); err != nil {
		return err
	}

	if input.ManualSnapshotRetentionPeriod != nil {
		if err := validateManualRetention(*input.ManualSnapshotRetentionPeriod); err != nil {
			return err
		}
	}

	return validateClusterSize(input.ClusterType, input.NumberOfNodes)
}

// validateModifyTarget checks a ModifyCluster input against the cluster. The
// caller holds m.mu.
func (m *Mock) validateModifyTarget(cluster *rdbdriver.Cluster, input *rdbdriver.ModifyInstanceInput) error {
	if err := m.validateModifyIdentity(cluster, input); err != nil {
		return err
	}

	if err := checkResize(cluster, input); err != nil {
		return err
	}

	encrypted := cluster.Encrypted
	if input.Encrypted != nil {
		encrypted = *input.Encrypted
	}

	if input.KmsKeyID != "" && !encrypted {
		return rdbdriver.NewParameterCombinationError("KmsKeyId can only be set on an encrypted cluster; set Encrypted to true")
	}

	return m.requireSecurityGroupsLocked(input.ClusterSecurityGroups)
}

// applyEncryption applies Encrypted and KmsKeyId. Turning encryption on without
// a key uses the account default key, and turning it off drops the key.
func applyEncryption(cluster *rdbdriver.Cluster, input *rdbdriver.ModifyInstanceInput) {
	if input.Encrypted != nil {
		cluster.Encrypted = *input.Encrypted
		cluster.KmsKeyID = resolveKMSKeyID(*input.Encrypted, input.KmsKeyID)
	} else if input.KmsKeyID != "" {
		cluster.KmsKeyID = input.KmsKeyID
	}
}

// recordModifyEventsLocked records an event for each change ModifyCluster made,
// and emits metrics after a resize. The caller holds m.mu.
func (m *Mock) recordModifyEventsLocked(
	ctx context.Context, before, after *rdbdriver.Cluster, input *rdbdriver.ModifyInstanceInput,
) {
	id := after.ID

	if before.ID != id {
		m.recordEvent(evClusterRenamed, id, before.ID)
	}

	if before.DBClusterParameterGroupName != after.DBClusterParameterGroupName {
		m.recordEvent(evClusterParameterGroup, id, id, after.DBClusterParameterGroupName)
	}

	if !slices.Equal(before.VPCSecurityGroups, after.VPCSecurityGroups) {
		m.recordEvent(evClusterVPCGroups, id, id)
	}

	if before.MaintenanceTrackName != after.MaintenanceTrackName {
		m.recordEvent(evClusterTrack, id, id, before.MaintenanceTrackName, after.MaintenanceTrackName)
	}

	if before.Port != after.Port {
		m.recordEvent(evClusterPort, id, id)
	}

	if input.MasterUserPassword != "" {
		m.recordEvent(evCredentialsUpdated, id, id)
	}

	// ModifyCluster always does a classic resize.
	if nodesChanged(before, after) {
		m.resizedLocked(ctx, id, true, m.opts.SettleDuration(settle.DefaultWarehouseResize))
	}
}
