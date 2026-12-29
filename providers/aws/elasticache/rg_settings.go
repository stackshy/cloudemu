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
	if (cfg.AuthTokenEnabled || cfg.AuthToken != "") && !cfg.TransitEncryptionEnabled {
		return newFault(cerrors.InvalidArgument, cachedriver.FaultInvalidParameterCombination,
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

// CheckReplicationGroupSettings checks a settings change without applying it,
// so a ModifyReplicationGroup is refused before any of its changes are made.
// It calls the networking mock, so the caller must hold no lock.
func (m *Mock) CheckReplicationGroupSettings(ctx context.Context, s cachedriver.ReplicationGroupSettings) error {
	if err := validateSnapshotSettings(s.SnapshotRetentionLimit, s.SnapshotWindow); err != nil {
		return err
	}

	if err := validateLogDelivery(s.LogDelivery); err != nil {
		return err
	}

	if err := validateAuthTokenChange(&s); err != nil {
		return err
	}

	return m.checkSecurityGroups(ctx, s.SecurityGroupIDs)
}

const authTokenDelete = "DELETE"

func validateAuthTokenChange(s *cachedriver.ReplicationGroupSettings) error {
	if s.AuthToken == nil {
		return nil
	}

	switch s.AuthTokenUpdateStrategy {
	case "", "ROTATE", "SET":
		if *s.AuthToken == "" {
			return newFault(cerrors.InvalidArgument, cachedriver.FaultInvalidParameterCombination,
				"An AuthToken is required with this AuthTokenUpdateStrategy")
		}
	case authTokenDelete:
	default:
		return cerrors.Newf(cerrors.InvalidArgument,
			"Invalid AuthTokenUpdateStrategy %q: must be ROTATE, SET or DELETE", s.AuthTokenUpdateStrategy)
	}

	return nil
}

// changeAuthToken gives the group's real engine, if any, the token of s. It
// returns the token the group has then.
func (m *Mock) changeAuthToken(ctx context.Context, id string, s *cachedriver.ReplicationGroupSettings) (string, error) {
	m.mu.Lock()
	rg, err := m.mutableReplicationGroup(id)
	m.mu.Unlock()

	if err != nil || s.AuthToken == nil {
		return rg.AuthToken, err
	}

	rg.AuthToken = *s.AuthToken

	if s.AuthTokenUpdateStrategy == authTokenDelete {
		rg.AuthToken = ""
	} else if !rg.TransitEncryptionEnabled {
		return "", newFault(cerrors.InvalidArgument, cachedriver.FaultInvalidParameterCombination,
			"The AUTH token is only supported when encryption-in-transit is enabled")
	}

	return rg.AuthToken, m.provisionPrimaryEndpoint(ctx, &rg)
}

// ModifyReplicationGroupSettings changes a replication group's snapshot
// retention, snapshot window, log delivery and AUTH token. AWS-only; the wire handler
// reaches it by type assertion.
func (m *Mock) ModifyReplicationGroupSettings(
	ctx context.Context, id string, s cachedriver.ReplicationGroupSettings,
) (*cachedriver.ReplicationGroup, error) {
	// Checked before taking mu: the networking mock has its own lock.
	if err := m.CheckReplicationGroupSettings(ctx, s); err != nil {
		return nil, err
	}

	token, err := m.changeAuthToken(ctx, id, &s)
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	rg, err := m.mutableReplicationGroup(id)
	if err != nil {
		return nil, err
	}

	if s.AuthToken != nil {
		rg.AuthToken, rg.AuthTokenEnabled = token, token != ""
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

	result := rg.Clone()
	result.Status = m.settleRGStatus(id, result.Status)

	return &result, nil
}
