package sql

import (
	"context"
	"sync"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

// TestConcurrentRetentionPatches sends patches of different fields at the same
// time. None may write back a stale value of a field it did not set.
func TestConcurrentRetentionPatches(t *testing.T) {
	ctx := context.Background()

	for range 200 {
		m := retentionMock(t, "db")

		var wg sync.WaitGroup

		for _, p := range []rdsdriver.LongTermRetentionPolicy{
			{WeeklyRetention: "P4W"}, {MonthlyRetention: "P12M"}, {YearlyRetention: "P5Y"}, {WeekOfYear: 20},
		} {
			p.Server, p.Database = "srv", "db"

			wg.Go(func() {
				if _, err := m.PatchLongTermRetention(ctx, &p); err != nil {
					t.Error(err)
				}
			})
		}

		for _, p := range []rdsdriver.ShortTermRetentionPolicy{{RetentionDays: 21}, {DiffBackupIntervalInHours: 24}} {
			p.Server, p.Database = "srv", "db"

			wg.Go(func() {
				if _, err := m.PatchShortTermRetention(ctx, &p); err != nil {
					t.Error(err)
				}
			})
		}

		wg.Wait()

		ltr, err := m.GetLongTermRetention(ctx, "srv", "db")
		requireNoError(t, err)
		assertEqual(t, rdsdriver.LongTermRetentionPolicy{Server: "srv", Database: "db",
			WeeklyRetention: "P4W", MonthlyRetention: "P12M", YearlyRetention: "P5Y", WeekOfYear: 20}, *ltr)

		str, err := m.GetShortTermRetention(ctx, "srv", "db")
		requireNoError(t, err)
		assertEqual(t, rdsdriver.ShortTermRetentionPolicy{Server: "srv", Database: "db",
			RetentionDays: 21, DiffBackupIntervalInHours: 24}, *str)

		if t.Failed() {
			return
		}
	}
}

func TestLongTermRetentionValidation(t *testing.T) {
	ctx := context.Background()
	m := retentionMock(t, "db")

	for _, tc := range []struct {
		weekly, monthly, yearly string
		week                    int
		want                    string
	}{
		{weekly: "P1W"}, {weekly: "P7D"}, {monthly: "P1Y6M"}, {weekly: "PT0S"}, {yearly: "P10Y", week: 52},
		{weekly: "P6D", want: "LongTermRetentionPolicyInvalid"},
		{yearly: "P11Y", week: 1, want: "LongTermRetentionPolicyInvalid"},
		{weekly: "abc", want: "LongTermRetentionPolicyInvalid"},
		{weekly: "P", want: "LongTermRetentionPolicyInvalid"},
		{weekly: "PT5H", want: "LongTermRetentionPolicyInvalid"},
		{yearly: "P1Y", want: "LongTermRetentionMissingWeekOfYear"},
		{weekly: "P1W", week: 53, want: "LongTermRetentionMissingWeekOfYear"},
	} {
		_, err := m.SetLongTermRetention(ctx, &rdsdriver.LongTermRetentionPolicy{Server: "srv", Database: "db",
			WeeklyRetention: tc.weekly, MonthlyRetention: tc.monthly, YearlyRetention: tc.yearly, WeekOfYear: tc.week})
		if (err == nil) != (tc.want == "") || armCode(err) != tc.want {
			t.Errorf("%+v = %v", tc, err)
		}
	}

	for _, patch := range []func() error{
		func() error {
			_, err := m.PatchLongTermRetention(ctx, &rdsdriver.LongTermRetentionPolicy{Server: "srv", Database: "none"})
			return err
		},
		func() error {
			_, err := m.PatchShortTermRetention(ctx, &rdsdriver.ShortTermRetentionPolicy{Server: "srv", Database: "none"})
			return err
		},
	} {
		if err := patch(); !cerrors.IsNotFound(err) {
			t.Errorf("patch of a missing database = %v, want NotFound", err)
		}
	}
}

func TestShortTermRetentionBasicTier(t *testing.T) {
	ctx := context.Background()
	m := retentionMock(t)

	_, err := m.CreateDatabase(ctx, rdsdriver.DatabaseConfig{Server: "srv", Name: "b", SKUName: "Basic", SKUTier: "Basic"})
	requireNoError(t, err)

	_, err = m.SetShortTermRetention(ctx, &rdsdriver.ShortTermRetentionPolicy{Server: "srv", Database: "b", RetentionDays: 7})
	requireNoError(t, err)

	_, err = m.SetShortTermRetention(ctx, &rdsdriver.ShortTermRetentionPolicy{Server: "srv", Database: "b", RetentionDays: 8})
	assertEqual(t, "InvalidBackupRetentionPeriod", armCode(err))
}
