package alloydb

import (
	alloydb "google.golang.org/api/alloydb/v1"

	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

// toBackupPolicy decodes the settings of a policy; its enabled flag travels
// apart from them.
func toBackupPolicy(in *alloydb.AutomatedBackupPolicy) *rdsdriver.AlloyDBAutomatedBackupPolicy {
	if in == nil {
		return nil
	}

	out := &rdsdriver.AlloyDBAutomatedBackupPolicy{BackupWindow: in.BackupWindow, Location: in.Location, Labels: in.Labels}

	if in.EncryptionConfig != nil {
		out.KMSKeyName = in.EncryptionConfig.KmsKeyName
	}

	if in.QuantityBasedRetention != nil {
		out.RetentionCount = in.QuantityBasedRetention.Count
	}

	if in.TimeBasedRetention != nil {
		out.RetentionPeriod = in.TimeBasedRetention.RetentionPeriod
	}

	if in.WeeklySchedule != nil {
		out.WeeklySchedule = &rdsdriver.AlloyDBWeeklySchedule{DaysOfWeek: in.WeeklySchedule.DaysOfWeek}

		for _, t := range in.WeeklySchedule.StartTimes {
			if t != nil {
				out.WeeklySchedule.StartTimes = append(out.WeeklySchedule.StartTimes,
					rdsdriver.AlloyDBTimeOfDay{Hours: t.Hours, Minutes: t.Minutes, Seconds: t.Seconds, Nanos: t.Nanos})
			}
		}
	}

	return out
}

// toWireBackupPolicy renders a cluster's automated backup policy.
func toWireBackupPolicy(info *rdsdriver.AlloyDBClusterInfo) *alloydb.AutomatedBackupPolicy {
	out := &alloydb.AutomatedBackupPolicy{Enabled: info.AutomatedBackupEnabled}

	p := info.AutomatedBackupPolicy
	if p == nil {
		return out
	}

	out.BackupWindow, out.Location, out.Labels = p.BackupWindow, p.Location, p.Labels

	if p.KMSKeyName != "" {
		out.EncryptionConfig = &alloydb.EncryptionConfig{KmsKeyName: p.KMSKeyName}
	}

	if p.RetentionCount != 0 {
		out.QuantityBasedRetention = &alloydb.QuantityBasedRetention{Count: p.RetentionCount}
	}

	if p.RetentionPeriod != "" {
		out.TimeBasedRetention = &alloydb.TimeBasedRetention{RetentionPeriod: p.RetentionPeriod}
	}

	if p.WeeklySchedule != nil {
		out.WeeklySchedule = &alloydb.WeeklySchedule{DaysOfWeek: p.WeeklySchedule.DaysOfWeek}

		for _, t := range p.WeeklySchedule.StartTimes {
			out.WeeklySchedule.StartTimes = append(out.WeeklySchedule.StartTimes,
				&alloydb.GoogleTypeTimeOfDay{Hours: t.Hours, Minutes: t.Minutes, Seconds: t.Seconds, Nanos: t.Nanos})
		}
	}

	return out
}
