package backup

import (
	"regexp"
	"time"

	"github.com/stackshy/cloudemu/v2/services/backup/driver"
)

// Limits the AWS Backup API reference documents.
const (
	minStartWindowMinutes = 60
	maxWindowMinutes      = 52_560_000
	defaultStartWindow    = 8 * time.Hour
	defaultCompleteWindow = 7 * hoursPerDay * time.Hour

	minWarmDays      = 1
	minColdDays      = 90
	maxRetentionDays = 36_500
	// removeLifecycle in a lifecycle member means never: an update clears the
	// member, and a new recovery point is made without it.
	removeLifecycle = -1
)

var roleARNPattern = regexp.MustCompile(`^arn:aws[a-z-]*:iam::\d{12}:role/.+$`)

func validateRoleARN(arn string) error {
	if !roleARNPattern.MatchString(arn) {
		return invalidParam("Invalid IAM role ARN: %s", arn)
	}

	return nil
}

// requireParams takes name, value pairs and rejects the first empty value.
func requireParams(pairs ...string) error {
	for i := 0; i+1 < len(pairs); i += 2 {
		if pairs[i+1] == "" {
			return missingParam(pairs[i] + " is required")
		}
	}

	return nil
}

// firstError returns the first error that is not nil.
func firstError(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}

	return nil
}

func validateWindows(start, complete *int64) error {
	if start != nil && (*start < minStartWindowMinutes || *start > maxWindowMinutes) {
		return invalidParam("StartWindowMinutes must be between %d and %d", minStartWindowMinutes, maxWindowMinutes)
	}

	if complete != nil && (*complete < 1 || *complete > maxWindowMinutes) {
		return invalidParam("CompleteWindowMinutes must be between 1 and %d", maxWindowMinutes)
	}

	return nil
}

// dayCount returns a lifecycle member, with an absent one as removeLifecycle.
func dayCount(d *int64) int64 {
	if d == nil {
		return removeLifecycle
	}

	return *d
}

// validateLifecycle checks a lifecycle's day counts. A recovery point has to
// stay in cold storage for at least 90 days.
func validateLifecycle(lc *driver.Lifecycle) error {
	if lc == nil {
		return nil
	}

	move, del := lc.MoveToColdStorageAfterDays, lc.DeleteAfterDays

	for _, d := range []int64{dayCount(move), dayCount(del)} {
		if d != removeLifecycle && (d < minWarmDays || d > maxRetentionDays) {
			return invalidParam("Lifecycle days must be between %d and %d", minWarmDays, maxRetentionDays)
		}
	}

	if dayCount(move) == removeLifecycle || dayCount(del) == removeLifecycle {
		return nil
	}

	if *del < *move+minColdDays {
		return invalidParam("DeleteAfterDays must be at least %d days after MoveToColdStorageAfterDays", minColdDays)
	}

	return nil
}

// retentionViolation says why a vault's Vault Lock rejects a lifecycle, or "".
// A recovery point without DeleteAfterDays is kept forever.
func retentionViolation(v *driver.Vault, lc *driver.Lifecycle) string {
	if !v.Locked {
		return ""
	}

	days := int64(removeLifecycle)
	if lc != nil {
		days = dayCount(lc.DeleteAfterDays)
	}

	forever := days == removeLifecycle

	if v.MinRetentionDays != nil && !forever && days < *v.MinRetentionDays {
		return "The retention period is shorter than the minimum retention period of the backup vault " + v.Name
	}

	if v.MaxRetentionDays != nil && (forever || days > *v.MaxRetentionDays) {
		return "The retention period is longer than the maximum retention period of the backup vault " + v.Name
	}

	return ""
}
