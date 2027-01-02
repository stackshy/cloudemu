package postgresflex

import (
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

// reasonInvalidParameterValue is the ARM error code of a value outside its enum.
const reasonInvalidParameterValue = "InvalidParameterValue"

// Azure PostgreSQL Flexible Server limits and enum values.
const (
	tierBurstable          = "Burstable"
	tierGeneralPurpose     = "GeneralPurpose"
	tierMemoryOptimized    = "MemoryOptimized"
	passwordAuthDisabled   = "Disabled"
	minStorageGB           = 32
	maxStorageGB           = 65536
	minBackupRetentionDays = 7
	maxBackupRetentionDays = 35
)

// invalidParameter refuses a value of a request with the ARM error code Azure uses.
func invalidParameter(format string, args ...any) error {
	return cerrors.NewReasonf(cerrors.InvalidArgument, reasonInvalidParameterValue, format, args...)
}

// checkHAMode refuses a highAvailability.mode that is not in the enum.
func checkHAMode(mode string) error {
	if rdsdriver.ValidHAMode(mode) {
		return nil
	}

	return invalidParameter("invalid highAvailability.mode: %s", mode)
}

// checkEngineVersion refuses a version Azure does not support.
func checkEngineVersion(version string) error {
	switch version {
	case "", "11", "12", "13", "14", "15", "16", "17", "18", "19":
		return nil
	default:
		return invalidParameter("invalid version: %s", version)
	}
}

// checkTier refuses a sku.tier that is not in the enum.
func checkTier(tier string) error {
	switch tier {
	case "", tierBurstable, tierGeneralPurpose, tierMemoryOptimized:
		return nil
	default:
		return invalidParameter("invalid sku.tier: %s", tier)
	}
}

// checkStorageSize refuses a storage size outside Azure's range; zero means defaulted.
func checkStorageSize(size int) error {
	if size == 0 {
		return nil
	}

	if size < minStorageGB || size > maxStorageGB {
		return invalidParameter("invalid storage.storageSizeGB: %d (must be between %d and %d)",
			size, minStorageGB, maxStorageGB)
	}

	return nil
}

// checkBackupRetention refuses a retention outside Azure's 7 to 35 days; zero means defaulted.
func checkBackupRetention(days int) error {
	if days == 0 {
		return nil
	}

	if days < minBackupRetentionDays || days > maxBackupRetentionDays {
		return invalidParameter("invalid backup.backupRetentionDays: %d (must be between %d and %d)",
			days, minBackupRetentionDays, maxBackupRetentionDays)
	}

	return nil
}

// checkHAForTier refuses zone-redundant high availability on the Burstable tier.
func checkHAForTier(mode, tier string) error {
	if tier == "" {
		tier = tierBurstable
	}

	if mode == rdsdriver.HAModeZoneRedundant && tier == tierBurstable {
		return invalidParameter("ZoneRedundant high availability is not supported on the Burstable tier")
	}

	return nil
}

// checkCreateConfig refuses a create whose values Azure does not accept.
func checkCreateConfig(cfg *rdsdriver.InstanceConfig) error {
	if err := checkEngineVersion(cfg.EngineVersion); err != nil {
		return err
	}

	if err := checkTier(cfg.SKUTier); err != nil {
		return err
	}

	if err := checkStorageSize(cfg.AllocatedStorage); err != nil {
		return err
	}

	if err := checkBackupRetention(cfg.BackupRetentionPeriod); err != nil {
		return err
	}

	return checkHAForTier(rdsdriver.HAModeOr(cfg.HighAvailabilityMode, cfg.MultiAZ), cfg.SKUTier)
}

// checkAdministrator refuses a new primary server without administratorLogin,
// unless password authentication is disabled (Microsoft Entra only). A replica
// inherits the administrator of its source, and a restore reuses the source's
// credentials, so both may leave it out.
func checkAdministrator(cfg *rdsdriver.InstanceConfig) error {
	if cfg.PasswordAuth == passwordAuthDisabled {
		return nil
	}

	if cfg.MasterUsername != "" || cfg.MasterInstanceName != "" {
		return nil
	}

	return invalidParameter("administratorLogin is required")
}

// majorVersion returns the leading major number of version, or zero.
func majorVersion(version string) int {
	major, _, _ := strings.Cut(version, ".")

	n, err := strconv.Atoi(major)
	if err != nil {
		return 0
	}

	return n
}

// checkVersionUpdate refuses an unknown version or a major downgrade.
func checkVersionUpdate(current, next string) error {
	if next == "" {
		return nil
	}

	if err := checkEngineVersion(next); err != nil {
		return err
	}

	if current != "" && majorVersion(next) < majorVersion(current) {
		return invalidParameter("engine version cannot be downgraded from %s to %s", current, next)
	}

	return nil
}

// checkStorageUpdate refuses storage outside Azure's range or smaller than the
// server currently has.
func checkStorageUpdate(current, next int) error {
	if next == 0 {
		return nil
	}

	if next < 0 {
		return checkStorageSize(next)
	}

	if current > 0 && next < current {
		return invalidParameter("storage size cannot be decreased from %d to %d GiB", current, next)
	}

	return checkStorageSize(next)
}

// checkModifyConfig refuses an update Azure does not accept against the stored server.
func checkModifyConfig(inst *rdsdriver.Instance, input *rdsdriver.ModifyInstanceInput) error {
	if err := checkTier(input.SKUTier); err != nil {
		return err
	}

	if err := checkVersionUpdate(inst.EngineVersion, input.EngineVersion); err != nil {
		return err
	}

	if err := checkStorageUpdate(inst.AllocatedStorage, input.AllocatedStorage); err != nil {
		return err
	}

	if input.BackupRetentionPeriod != 0 {
		if err := checkBackupRetention(input.BackupRetentionPeriod); err != nil {
			return err
		}
	}

	// Only check the pair when the request sets the tier or the HA mode, so a
	// tags-only update of a server from saved state with an inconsistent pair
	// still succeeds.
	if input.SKUTier == "" && input.HighAvailabilityMode == "" && input.MultiAZ == nil {
		return nil
	}

	next := *inst
	applyModify(&next, input)

	return checkHAForTier(next.HighAvailabilityMode, next.SKUTier)
}

// nameInUse refuses a create whose name a server of another resource group has.
func nameInUse(id string) error {
	return cerrors.NewReason(cerrors.FailedPrecondition, rdsdriver.ReasonServerNameInUse, "server name "+id+" is already in use")
}

// outOfScope answers a request for a server of another resource group.
func outOfScope(id string) error {
	return cerrors.New(cerrors.NotFound, "server "+id+" not found")
}
