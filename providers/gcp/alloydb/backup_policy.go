package alloydb

import (
	"slices"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

const (
	// defaultBackupWindow is the window AlloyDB uses when the policy sets none.
	defaultBackupWindow = "3600s"
	// minBackupWindow is the shortest window AlloyDB takes.
	minBackupWindow = 5 * time.Minute
)

func cloneBackupPolicy(p *rdsdriver.AlloyDBAutomatedBackupPolicy) *rdsdriver.AlloyDBAutomatedBackupPolicy {
	if p == nil {
		return nil
	}

	out := *p
	out.Labels = copyTags(p.Labels)
	out.WeeklySchedule = cloneWeeklySchedule(p.WeeklySchedule)

	return &out
}

func cloneWeeklySchedule(s *rdsdriver.AlloyDBWeeklySchedule) *rdsdriver.AlloyDBWeeklySchedule {
	if s == nil {
		return nil
	}

	return &rdsdriver.AlloyDBWeeklySchedule{DaysOfWeek: slices.Clone(s.DaysOfWeek), StartTimes: slices.Clone(s.StartTimes)}
}

// newBackupPolicy checks p and returns a copy with AlloyDB's defaults filled
// in for a cluster in location. Nil stays nil.
func newBackupPolicy(p *rdsdriver.AlloyDBAutomatedBackupPolicy, location string) (*rdsdriver.AlloyDBAutomatedBackupPolicy, error) {
	if p == nil {
		return nil, nil
	}

	out := cloneBackupPolicy(p)
	if out.BackupWindow == "" {
		out.BackupWindow = defaultBackupWindow
	}

	if out.Location == "" {
		out.Location = location
	}

	window, err := time.ParseDuration(out.BackupWindow)
	if err != nil {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "automatedBackupPolicy.backupWindow %q is not a duration", out.BackupWindow)
	}

	if window < minBackupWindow {
		return nil, cerrors.Newf(cerrors.InvalidArgument,
			"automatedBackupPolicy.backupWindow must be at least 5 minutes, got %q", out.BackupWindow)
	}

	if out.RetentionPeriod == "" {
		return out, nil
	}

	if out.RetentionCount != 0 {
		return nil, cerrors.New(cerrors.InvalidArgument,
			"automatedBackupPolicy takes one of quantityBasedRetention and timeBasedRetention")
	}

	if _, err = time.ParseDuration(out.RetentionPeriod); err != nil {
		return nil, cerrors.Newf(cerrors.InvalidArgument,
			"automatedBackupPolicy.timeBasedRetention.retentionPeriod %q is not a duration", out.RetentionPeriod)
	}

	return out, nil
}

// applyBackupUpdate changes the automated backups in e as update says. A nil
// update changes nothing.
func applyBackupUpdate(e *clusterExtra, update *rdsdriver.AlloyDBAutomatedBackupUpdate, location string) error {
	if update == nil {
		return nil
	}

	next, enabled, err := mergeBackupPolicy(e, update)
	if err != nil {
		return err
	}

	policy, err := newBackupPolicy(next, location)
	if err != nil {
		return err
	}

	e.AutomatedBackupPolicy, e.AutomatedBackupEnabled = policy, enabled

	return nil
}

// mergeBackupPolicy is the policy and enabled flag that update asks for: its
// own when it names no fields, else those in e with the named fields
// overwritten. A field that update names and leaves empty is cleared.
func mergeBackupPolicy(
	e *clusterExtra, update *rdsdriver.AlloyDBAutomatedBackupUpdate,
) (policy *rdsdriver.AlloyDBAutomatedBackupPolicy, enabled bool, err error) {
	if len(update.Fields) == 0 {
		return update.Policy, update.Enabled, nil
	}

	enabled = e.AutomatedBackupEnabled

	var next, from rdsdriver.AlloyDBAutomatedBackupPolicy

	if e.AutomatedBackupPolicy != nil {
		next = *e.AutomatedBackupPolicy
	}

	if update.Policy != nil {
		from = *update.Policy
	}

	for _, field := range update.Fields {
		if field == "enabled" {
			enabled = update.Enabled
			continue
		}

		if !setPolicyField(&next, &from, field) {
			return nil, false, cerrors.Newf(cerrors.InvalidArgument, "unknown field automatedBackupPolicy.%s in the update mask", field)
		}
	}

	return &next, enabled, nil
}

// setPolicyField copies one field, named in the API's JSON form, between
// policies and reports whether the policy has it. The two retentions are a
// oneof: setting one drops the other.
func setPolicyField(to, from *rdsdriver.AlloyDBAutomatedBackupPolicy, field string) bool {
	switch field {
	case "backupWindow":
		to.BackupWindow = from.BackupWindow
	case "location":
		to.Location = from.Location
	case "encryptionConfig":
		to.KMSKeyName = from.KMSKeyName
	case "labels":
		to.Labels = from.Labels
	case "weeklySchedule":
		to.WeeklySchedule = from.WeeklySchedule
	case "quantityBasedRetention":
		to.RetentionCount, to.RetentionPeriod = from.RetentionCount, ""
	case "timeBasedRetention":
		to.RetentionCount, to.RetentionPeriod = 0, from.RetentionPeriod
	default:
		return false
	}

	return true
}
