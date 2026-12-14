package elasticache

import (
	"context"
	"regexp"
	"slices"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
)

// maxSnapshotRetention is the most days ElastiCache keeps automatic snapshots.
const maxSnapshotRetention = 35

// Log delivery values ElastiCache accepts.
const (
	logStatusActive = "active"
)

// snapshotWindowRE is the hh24:mi-hh24:mi daily snapshot window format.
var snapshotWindowRE = regexp.MustCompile(`^([01]\d|2[0-3]):[0-5]\d-([01]\d|2[0-3]):[0-5]\d$`)

// validateRGSettings checks the encryption, backup and log delivery settings
// of a replication group create.
func validateRGSettings(cfg *cachedriver.ReplicationGroupConfig) error {
	if cfg.AuthTokenEnabled && !cfg.TransitEncryptionEnabled {
		return newFault(cerrors.InvalidArgument, FaultInvalidParameterCombination,
			"The AUTH token is only supported when encryption-in-transit is enabled")
	}

	if err := validateSnapshotSettings(&cfg.SnapshotRetentionLimit, &cfg.SnapshotWindow); err != nil {
		return err
	}

	return validateLogDelivery(cfg.LogDelivery)
}

// validateSnapshotSettings checks a retention limit and window; nil means the
// setting is not being changed.
func validateSnapshotSettings(retention *int, window *string) error {
	if retention != nil && (*retention < 0 || *retention > maxSnapshotRetention) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"SnapshotRetentionLimit must be between 0 and %d", maxSnapshotRetention)
	}

	if window != nil && *window != "" && !snapshotWindowRE.MatchString(*window) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"Invalid SnapshotWindow %q: the format is hh24:mi-hh24:mi", *window)
	}

	return nil
}

func validateLogDelivery(reqs []cachedriver.LogDeliveryRequest) error {
	for i := range reqs {
		r := &reqs[i]

		if r.LogType != "slow-log" && r.LogType != "engine-log" {
			return cerrors.Newf(cerrors.InvalidArgument, "Invalid LogType %q: must be slow-log or engine-log", r.LogType)
		}

		if !r.Enabled {
			continue
		}

		switch {
		case r.DestinationType != "cloudwatch-logs" && r.DestinationType != "kinesis-firehose":
			return cerrors.Newf(cerrors.InvalidArgument,
				"Invalid DestinationType %q: must be cloudwatch-logs or kinesis-firehose", r.DestinationType)
		case r.LogFormat != "text" && r.LogFormat != "json":
			return cerrors.Newf(cerrors.InvalidArgument, "Invalid LogFormat %q: must be text or json", r.LogFormat)
		case r.Destination == "":
			return cerrors.Newf(cerrors.InvalidArgument, "DestinationDetails is required for %s", r.LogType)
		}
	}

	return nil
}

// applyLogDelivery returns current with each request applied: an enabled
// request adds or replaces the delivery for its LogType, a disabled one
// removes it.
func applyLogDelivery(
	current []cachedriver.LogDeliveryConfiguration, reqs []cachedriver.LogDeliveryRequest,
) []cachedriver.LogDeliveryConfiguration {
	out := append([]cachedriver.LogDeliveryConfiguration(nil), current...)

	for i := range reqs {
		r := &reqs[i]

		out = slicesDeleteLogType(out, r.LogType)

		if r.Enabled {
			cfg := r.LogDeliveryConfiguration
			cfg.Status = logStatusActive
			out = append(out, cfg)
		}
	}

	return out
}

func slicesDeleteLogType(in []cachedriver.LogDeliveryConfiguration, logType string) []cachedriver.LogDeliveryConfiguration {
	out := in[:0]

	for _, c := range in {
		if c.LogType != logType {
			out = append(out, c)
		}
	}

	return out
}

// ValidateReplicationGroupSettings checks a settings change without applying
// it, so the wire handler can reject a ModifyReplicationGroup before any of
// its other changes are made.
func ValidateReplicationGroupSettings(s cachedriver.ReplicationGroupSettings) error {
	if err := validateSnapshotSettings(s.SnapshotRetentionLimit, s.SnapshotWindow); err != nil {
		return err
	}

	return validateLogDelivery(s.LogDelivery)
}

// CheckSecurityGroups reports whether every security group id exists, so the
// wire handler can reject a ModifyReplicationGroup before it applies anything.
// It calls the networking mock, so the caller must hold no lock.
func (m *Mock) CheckSecurityGroups(ctx context.Context, ids []string) error {
	return m.checkSecurityGroups(ctx, ids)
}

// ModifyReplicationGroupSettings changes a replication group's snapshot
// retention, snapshot window and log delivery. AWS-only; the wire handler
// reaches it by type assertion.
func (m *Mock) ModifyReplicationGroupSettings(
	ctx context.Context, id string, s cachedriver.ReplicationGroupSettings,
) (*cachedriver.ReplicationGroup, error) {
	if err := ValidateReplicationGroupSettings(s); err != nil {
		return nil, err
	}

	// Resolved before taking mu: the networking mock has its own lock.
	if err := m.checkSecurityGroups(ctx, s.SecurityGroupIDs); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	rg, err := m.mutableReplicationGroup(id)
	if err != nil {
		return nil, err
	}

	if s.SnapshotRetentionLimit != nil {
		rg.SnapshotRetentionLimit = *s.SnapshotRetentionLimit
	}

	if s.SnapshotWindow != nil {
		rg.SnapshotWindow = *s.SnapshotWindow
	}

	if len(s.SecurityGroupIDs) > 0 {
		rg.SecurityGroupIDs = slices.Clone(s.SecurityGroupIDs)
	}

	rg.LogDeliveryConfigurations = applyLogDelivery(rg.LogDeliveryConfigurations, s.LogDelivery)
	m.replicationGroups.Set(id, rg)

	result := cloneReplicationGroup(&rg)
	result.Status = m.settleRGStatus(id, result.Status)

	return &result, nil
}
