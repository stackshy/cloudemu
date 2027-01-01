package sql

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

// Azure defaults for a database that never set its retention policies, and
// for a server's connection policy.
const (
	defaultSTRDays          = 7
	defaultSTRDiffHours     = 12
	minSTRDays              = 1
	maxSTRDays              = 35
	maxSTRDaysBasic         = 7
	basicTier               = "Basic"
	maxWeekOfYear           = 52
	maxLTRYears             = 10
	daysPerYear             = 365
	daysPerMonth            = 30
	daysPerWeek             = 7
	zeroRetention           = "PT0S"
	defaultConnectionPolicy = "Default"
)

var (
	_ rdsdriver.DatabaseRetentionPolicies = (*Mock)(nil)
	_ rdsdriver.DatabaseRetentionPatches  = (*Mock)(nil)
	_ rdsdriver.ServerConnectionPolicies  = (*Mock)(nil)
)

func (m *Mock) requireDatabase(server, database string) error {
	if _, ok := m.databases.Get(dbKey(server, database)); !ok {
		return cerrors.Newf(cerrors.NotFound, "database %q not found on server %q", database, server)
	}

	return nil
}

// SetShortTermRetention stores a database's short-term retention policy.
// retentionDays must be 1-35 (1-7 for a Basic database) and
// diffBackupIntervalInHours 12 or 24.
func (m *Mock) SetShortTermRetention(
	_ context.Context, in *rdsdriver.ShortTermRetentionPolicy,
) (*rdsdriver.ShortTermRetentionPolicy, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.storeShortTermLocked(*in)
}

// PatchShortTermRetention stores the fields in sets and keeps the others.
//
//cloudemu:name SetShortTermRetention
func (m *Mock) PatchShortTermRetention(
	_ context.Context, in *rdsdriver.ShortTermRetentionPolicy,
) (*rdsdriver.ShortTermRetentionPolicy, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	p := *in

	cur, err := m.shortTermLocked(p.Server, p.Database)
	if err != nil {
		return nil, err
	}

	p.RetentionDays = orDefaultInt(p.RetentionDays, cur.RetentionDays)
	p.DiffBackupIntervalInHours = orDefaultInt(p.DiffBackupIntervalInHours, cur.DiffBackupIntervalInHours)

	return m.storeShortTermLocked(p)
}

// storeShortTermLocked validates and stores p. The caller holds the write lock.
func (m *Mock) storeShortTermLocked(p rdsdriver.ShortTermRetentionPolicy) (*rdsdriver.ShortTermRetentionPolicy, error) {
	if err := m.requireDatabase(p.Server, p.Database); err != nil {
		return nil, err
	}

	p.RetentionDays = orDefaultInt(p.RetentionDays, defaultSTRDays)
	p.DiffBackupIntervalInHours = orDefaultInt(p.DiffBackupIntervalInHours, defaultSTRDiffHours)

	maxDays := maxSTRDays
	if db, _ := m.databases.Get(dbKey(p.Server, p.Database)); strings.EqualFold(db.SKUTier, basicTier) {
		maxDays = maxSTRDaysBasic
	}

	if p.RetentionDays < minSTRDays || p.RetentionDays > maxDays {
		return nil, cerrors.NewReason(cerrors.InvalidArgument, rdsdriver.ReasonInvalidBackupRetentionPeriod, fmt.Sprintf(
			"The retention days of %d is not a valid configuration. Valid backup retention in days must be between %d and %d",
			p.RetentionDays, minSTRDays, maxDays))
	}

	if p.DiffBackupIntervalInHours != defaultSTRDiffHours && p.DiffBackupIntervalInHours != 2*defaultSTRDiffHours {
		return nil, cerrors.NewReason(cerrors.InvalidArgument, rdsdriver.ReasonInvalidDiffBackupIntervalHours, fmt.Sprintf(
			"The differential backup interval hours of %d is not a valid configuration. "+
				"Valid differential backup interval must be 12 or 24 hours.", p.DiffBackupIntervalInHours))
	}

	m.str.Set(dbKey(p.Server, p.Database), p)

	return &p, nil
}

// shortTermLocked returns the stored policy or the default. The caller holds
// the lock.
func (m *Mock) shortTermLocked(server, database string) (*rdsdriver.ShortTermRetentionPolicy, error) {
	if err := m.requireDatabase(server, database); err != nil {
		return nil, err
	}

	p, ok := m.str.Get(dbKey(server, database))
	if !ok {
		p = rdsdriver.ShortTermRetentionPolicy{Server: server, Database: database,
			RetentionDays: defaultSTRDays, DiffBackupIntervalInHours: defaultSTRDiffHours}
	}

	return &p, nil
}

// GetShortTermRetention returns a database's policy, or the default.
func (m *Mock) GetShortTermRetention(
	_ context.Context, server, database string,
) (*rdsdriver.ShortTermRetentionPolicy, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.shortTermLocked(server, database)
}

// SetLongTermRetention stores a database's long-term retention policy. Empty
// durations default to PT0S, which turns that retention off.
func (m *Mock) SetLongTermRetention(
	_ context.Context, in *rdsdriver.LongTermRetentionPolicy,
) (*rdsdriver.LongTermRetentionPolicy, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.storeLongTermLocked(in)
}

// PatchLongTermRetention stores the fields in sets and keeps the others.
//
//cloudemu:name SetLongTermRetention
func (m *Mock) PatchLongTermRetention(
	_ context.Context, in *rdsdriver.LongTermRetentionPolicy,
) (*rdsdriver.LongTermRetentionPolicy, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	p := *in

	cur, err := m.longTermLocked(p.Server, p.Database)
	if err != nil {
		return nil, err
	}

	p.WeeklyRetention = orDefault(p.WeeklyRetention, cur.WeeklyRetention)
	p.MonthlyRetention = orDefault(p.MonthlyRetention, cur.MonthlyRetention)
	p.YearlyRetention = orDefault(p.YearlyRetention, cur.YearlyRetention)
	p.WeekOfYear = orDefaultInt(p.WeekOfYear, cur.WeekOfYear)

	return m.storeLongTermLocked(&p)
}

// storeLongTermLocked validates in and stores a copy. The caller holds the write
// lock.
func (m *Mock) storeLongTermLocked(in *rdsdriver.LongTermRetentionPolicy) (*rdsdriver.LongTermRetentionPolicy, error) {
	p := *in

	if err := m.requireDatabase(p.Server, p.Database); err != nil {
		return nil, err
	}

	p.WeeklyRetention = orDefault(p.WeeklyRetention, zeroRetention)
	p.MonthlyRetention = orDefault(p.MonthlyRetention, zeroRetention)
	p.YearlyRetention = orDefault(p.YearlyRetention, zeroRetention)

	for _, d := range []string{p.WeeklyRetention, p.MonthlyRetention, p.YearlyRetention} {
		if !validLongTermRetention(d) {
			return nil, cerrors.NewReason(cerrors.InvalidArgument, rdsdriver.ReasonLongTermRetentionInvalid, fmt.Sprintf(
				"Long Term Retention policy is invalid. %q is not an ISO 8601 duration between 7 days and 10 years.", d))
		}
	}

	if p.WeekOfYear < 0 || p.WeekOfYear > maxWeekOfYear || (p.WeekOfYear == 0 && !isZeroDuration(p.YearlyRetention)) {
		return nil, cerrors.NewReason(cerrors.InvalidArgument, rdsdriver.ReasonLongTermRetentionMissingWeek,
			"WeekOfYear is required to be set between 1 and 52 in order to set yearly retention.")
	}

	p.WeekOfYear = orDefaultInt(p.WeekOfYear, 1)

	m.ltr.Set(dbKey(p.Server, p.Database), p)

	return &p, nil
}

// longTermLocked returns the stored policy or the default. The caller holds the
// lock.
func (m *Mock) longTermLocked(server, database string) (*rdsdriver.LongTermRetentionPolicy, error) {
	if err := m.requireDatabase(server, database); err != nil {
		return nil, err
	}

	p, ok := m.ltr.Get(dbKey(server, database))
	if !ok {
		p = rdsdriver.LongTermRetentionPolicy{Server: server, Database: database, WeeklyRetention: zeroRetention,
			MonthlyRetention: zeroRetention, YearlyRetention: zeroRetention, WeekOfYear: 1}
	}

	return &p, nil
}

// GetLongTermRetention returns a database's policy, or the default.
func (m *Mock) GetLongTermRetention(
	_ context.Context, server, database string,
) (*rdsdriver.LongTermRetentionPolicy, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.longTermLocked(server, database)
}

// durationDays returns the length in days of an ISO 8601 duration made of
// years, months, weeks and days. A time part only counts as zero (PT0S).
func durationDays(s string) (int, bool) {
	parts := regexp.MustCompile(`^P(?:(\d{1,4})Y)?(?:(\d{1,4})M)?(?:(\d{1,4})W)?(?:(\d{1,4})D)?(T(?:0+[HMS])+)?$`).FindStringSubmatch(s)
	if parts == nil || s == "P" {
		return 0, false
	}

	days := 0

	for i, unit := range []int{daysPerYear, daysPerMonth, daysPerWeek, 1} {
		n, _ := strconv.Atoi(parts[i+1]) // digits only, empty is 0
		days += n * unit
	}

	return days, true
}

func isZeroDuration(s string) bool {
	days, ok := durationDays(s)

	return ok && days == 0
}

// validLongTermRetention accepts zero (off) or 7 days to 10 years, the range
// az sql db ltr-policy documents.
func validLongTermRetention(s string) bool {
	days, ok := durationDays(s)

	return ok && (days == 0 || (days >= daysPerWeek && days <= maxLTRYears*daysPerYear))
}

// SetConnectionPolicy stores a server's connection type: Default, Proxy or
// Redirect (case-insensitive, stored in canonical case).
func (m *Mock) SetConnectionPolicy(_ context.Context, server, connectionType string) (string, error) {
	canonical := ""

	for _, v := range []string{defaultConnectionPolicy, "Proxy", "Redirect"} {
		if strings.EqualFold(v, connectionType) {
			canonical = v
		}
	}

	if canonical == "" {
		return "", cerrors.Newf(cerrors.InvalidArgument,
			"connectionType %q is invalid: it must be Default, Proxy or Redirect", connectionType)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.clusters.Get(server); !ok {
		return "", cerrors.Newf(cerrors.NotFound, "server %q not found", server)
	}

	m.connPolicies.Set(server, canonical)

	return canonical, nil
}

// GetConnectionPolicy returns a server's connection type, or Default.
func (m *Mock) GetConnectionPolicy(_ context.Context, server string) (string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if _, ok := m.clusters.Get(server); !ok {
		return "", cerrors.Newf(cerrors.NotFound, "server %q not found", server)
	}

	if v, ok := m.connPolicies.Get(server); ok {
		return v, nil
	}

	return defaultConnectionPolicy, nil
}
