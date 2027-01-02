package cloudsql

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

// initialSettingsVersion is the settings.settingsVersion a new instance reports.
const initialSettingsVersion int64 = 1

// maxQualifiedNameLen caps "project-ID:instance-ID", the limit Cloud SQL puts
// on instance names.
const maxQualifiedNameLen = 98

// Cloud SQL settings.activationPolicy values that change the instance state.
const (
	activationAlways = "ALWAYS"
	activationNever  = "NEVER"
)

// Default databaseVersion for the engine family names the typed Go API accepts.
const (
	defaultMySQLVersion     = "MYSQL_8_0"
	defaultPostgresVersion  = "POSTGRES_16"
	defaultSQLServerVersion = "SQLSERVER_2019_STANDARD"
)

var (
	// instanceNameRE: lowercase letters, digits and hyphens, starting with a
	// letter and not ending with a hyphen.
	instanceNameRE = regexp.MustCompile(`^[a-z]([a-z0-9-]*[a-z0-9])?$`)

	// databaseVersionRE covers the Cloud SQL databaseVersion enum families:
	// MYSQL_5_1..8_4 (with 8.0 minors), POSTGRES_9_6..18 and SQLSERVER_<year>_<edition>.
	databaseVersionRE = regexp.MustCompile(
		`^(MYSQL_\d+_\d+(_\d+)?|POSTGRES_\d+(_\d+)?|SQLSERVER_\d{4}_(STANDARD|ENTERPRISE|EXPRESS|WEB))$`)

	// tierRE is deliberately permissive: any db-<segment>(-<segment>)* shape, so
	// new machine families (perf-optimized-N-*, custom-*, future ones) are accepted.
	tierRE = regexp.MustCompile(`^db-[a-zA-Z0-9]+(-[a-zA-Z0-9]+)*$`)
)

func validDatabaseVersion(v string) bool { return databaseVersionRE.MatchString(v) }

func validTier(t string) bool { return tierRE.MatchString(t) }

// normalizeDatabaseVersion maps the engine family names of the shared driver
// contract ("mysql", "postgres", ...) to a default Cloud SQL databaseVersion so
// typed Go callers keep working. Anything else is returned unchanged.
func normalizeDatabaseVersion(engine string) string {
	switch strings.ToLower(engine) {
	case "mysql":
		return defaultMySQLVersion
	case "postgres", "postgresql":
		return defaultPostgresVersion
	case "sqlserver":
		return defaultSQLServerVersion
	default:
		return engine
	}
}

func invalidVersionErr(v string) error {
	return cerrors.Newf(cerrors.InvalidArgument, "Invalid request: Invalid value for databaseVersion: %q.", v)
}

func invalidTierErr(t string) error {
	return cerrors.Newf(cerrors.InvalidArgument, "Invalid request: Invalid Tier (%s) for (ENTERPRISE) Edition.", t)
}

// validateInstanceName applies the Cloud SQL instance ID rules, counting the
// project ID toward the length limit as Cloud SQL does.
func validateInstanceName(projectID, id string) error {
	if len(projectID)+1+len(id) > maxQualifiedNameLen || !instanceNameRE.MatchString(id) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"Invalid request: Invalid instance name: %q. Use lowercase letters, numbers and hyphens, "+
				"starting with a letter and not ending with a hyphen; project-ID:instance-ID must be %d characters or less.",
			id, maxQualifiedNameLen)
	}

	return nil
}

// validateInstanceConfig applies Cloud SQL's insert-time field rules.
func validateInstanceConfig(projectID string, cfg *rdsdriver.InstanceConfig) error {
	if err := validateInstanceName(projectID, cfg.ID); err != nil {
		return err
	}

	if !validDatabaseVersion(cfg.Engine) {
		return invalidVersionErr(cfg.Engine)
	}

	if cfg.InstanceClass != "" && !validTier(cfg.InstanceClass) {
		return invalidTierErr(cfg.InstanceClass)
	}

	return nil
}

func settingsVersionErr() error {
	return fmt.Errorf("%w: %w", rdsdriver.ErrSettingsVersionMismatch,
		cerrors.New(cerrors.FailedPrecondition, "Precondition check failed."))
}

// checkModifyLocked runs every check of an update before anything is changed,
// so a rejected update leaves the instance, its password and its state alone.
// The caller holds the lock.
func (m *Mock) checkModifyLocked(ctx context.Context, inst *rdsdriver.Instance, input *rdsdriver.ModifyInstanceInput) error {
	if input.GCPSettingsVersion != 0 && input.GCPSettingsVersion != max(inst.GCPSettingsVersion, initialSettingsVersion) {
		return settingsVersionErr()
	}

	if input.EngineVersion != "" && !validDatabaseVersion(input.EngineVersion) {
		return invalidVersionErr(input.EngineVersion)
	}

	if input.InstanceClass != "" && !validTier(input.InstanceClass) {
		return invalidTierErr(input.InstanceClass)
	}

	return m.checkActivationLocked(ctx, inst, input.GCPActivationPolicy)
}

// checkActivationLocked reports whether the start or stop an activationPolicy
// asks for can be applied, using the same rules as StartInstance/StopInstance.
func (m *Mock) checkActivationLocked(ctx context.Context, inst *rdsdriver.Instance, policy string) error {
	var from, to, verb string

	switch policy {
	case activationAlways:
		from, to, verb = rdsdriver.StateStopped, rdsdriver.StateAvailable, "start"
	case activationNever:
		if err := m.stopGuardLocked(ctx, inst); err != nil {
			return err
		}

		from, to, verb = rdsdriver.StateAvailable, rdsdriver.StateStopped, "stop"
	default:
		return nil
	}

	if inst.State != from && inst.State != to {
		return cerrors.Newf(cerrors.FailedPrecondition,
			"Cloud SQL instance %q is in state %q; %s requires %q", inst.ID, inst.State, verb, from)
	}

	return nil
}

// stopGuardLocked refuses to stop a read replica or a primary that still has
// read replicas, as Cloud SQL does. The caller holds the lock.
func (m *Mock) stopGuardLocked(ctx context.Context, inst *rdsdriver.Instance) error {
	if inst.ReadReplicaSource != "" {
		return cerrors.Newf(cerrors.FailedPrecondition,
			"Cloud SQL instance %q is a read replica and cannot be stopped; promote or delete it instead", inst.ID)
	}

	if reps := m.liveReplicas(ctx, inst); len(reps) > 0 {
		return cerrors.Newf(cerrors.FailedPrecondition,
			"Cloud SQL instance %q cannot be stopped because it has read replicas %v; delete them first", inst.ID, reps)
	}

	return nil
}

// applyActivationLocked starts or stops the instance for an activationPolicy
// that checkActivationLocked has already accepted. The caller holds the lock.
func (m *Mock) applyActivationLocked(ctx context.Context, id, policy string) error {
	switch policy {
	case activationAlways:
		return m.transitionInstanceLocked(ctx, id, rdsdriver.StateStopped, rdsdriver.StateAvailable, cpuMetricRunning, connRunning, "start")
	case activationNever:
		return m.transitionInstanceLocked(ctx, id, rdsdriver.StateAvailable, rdsdriver.StateStopped, cpuMetricStopped, 0, "stop")
	default:
		return nil
	}
}
