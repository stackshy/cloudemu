package rds

import (
	"strconv"
	"strings"

	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

const (
	enginePostgres       = "postgres"
	engineAuroraPostgres = "aurora-postgresql"
	engineAuroraMySQL    = "aurora-mysql"
	defaultGroupPrefix   = "default."
	pgSingleMajorFrom    = 10
)

// versionNumbers returns the numeric dotted tokens of an engine version,
// skipping non-numeric labels ("8.0.mysql_aurora.3.05.2" -> 8,0,3,5,2).
func versionNumbers(v string) []int {
	var out []int

	for _, tok := range strings.Split(v, ".") {
		if n, err := strconv.Atoi(tok); err == nil {
			out = append(out, n)
		}
	}

	return out
}

func joinInts(nums []int) string {
	parts := make([]string, len(nums))
	for i, n := range nums {
		parts[i] = strconv.Itoa(n)
	}

	return strings.Join(parts, ".")
}

func firstN(nums []int, n int) []int {
	if len(nums) < n {
		return nums
	}

	return nums[:n]
}

// engineMajor returns the major-version identity of an engine version, "" when
// the version has no parseable number. PostgreSQL 10+ has a single-component
// major; sqlserver/oracle use the leading component; Aurora MySQL also keys on
// the Aurora major (2.x vs 3.x); everything else uses two components.
func engineMajor(engine, version string) string {
	nums := versionNumbers(version)
	if len(nums) == 0 {
		return ""
	}

	switch {
	case engine == enginePostgres || engine == engineAuroraPostgres:
		if nums[0] >= pgSingleMajorFrom {
			return joinInts(nums[:1])
		}

		return joinInts(firstN(nums, 2)) //nolint:mnd // pre-10 majors are two components
	case strings.HasPrefix(engine, "sqlserver-") || strings.HasPrefix(engine, "oracle-"):
		return joinInts(nums[:1])
	case engine == engineAuroraMySQL:
		key := joinInts(firstN(nums, 2)) //nolint:mnd // MySQL compatibility major
		if len(nums) > 2 {               //nolint:mnd // Aurora major is the third numeric token
			key += "|" + strconv.Itoa(nums[2])
		}

		return key
	default:
		return joinInts(firstN(nums, 2)) //nolint:mnd // two-component major
	}
}

// isMajorVersionUpgrade reports whether moving cur -> next changes the major.
func isMajorVersionUpgrade(engine, cur, next string) bool {
	a, b := engineMajor(engine, cur), engineMajor(engine, next)

	return a != "" && b != "" && a != b
}

// isVersionDowngrade reports whether next is numerically lower than cur.
func isVersionDowngrade(cur, next string) bool {
	a, b := versionNumbers(cur), versionNumbers(next)
	if len(a) == 0 || len(b) == 0 {
		return false
	}

	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] != b[i] {
			return b[i] < a[i]
		}
	}

	return false
}

// familyForVersion returns the parameter-group family of an engine version
// ("" for engines without a modeled family).
func familyForVersion(engine, version string) string {
	if _, ok := engineFamily[engine]; !ok {
		return ""
	}

	major := engineMajor(engine, version)
	if major == "" {
		return ""
	}

	if i := strings.Index(major, "|"); i >= 0 {
		major = major[:i]
	}

	return engine + major
}

// upgradeCheck carries the inputs of the engine-version change validation.
type upgradeCheck struct {
	engine, current, next string
	allowMajor            bool
	// currentGroup / newGroup are the resource's present parameter group and the
	// one named on the request; lookupFamily resolves a custom group's family.
	currentGroup, newGroup string
	lookupFamily           func(name string) (string, bool)
	kind                   string // "DB instance" or "DB cluster"
}

// validate applies the ModifyDBInstance / ModifyDBCluster engine-version rules:
// downgrades are rejected, a major upgrade needs AllowMajorVersionUpgrade, and a
// major upgrade needs a parameter group of the new family.
func (c *upgradeCheck) validate() error {
	if c.next == "" || c.next == c.current {
		return nil
	}

	if isVersionDowngrade(c.current, c.next) {
		return rdsdriver.NewParameterCombinationError(
			"Cannot upgrade " + c.engine + " from " + c.current + " to " + c.next)
	}

	if !isMajorVersionUpgrade(c.engine, c.current, c.next) {
		return nil
	}

	if !c.allowMajor {
		return rdsdriver.NewParameterCombinationError(
			"The AllowMajorVersionUpgrade flag must be present when upgrading to a new major version.")
	}

	return c.validateGroup()
}

func (c *upgradeCheck) validateGroup() error {
	newFam := familyForVersion(c.engine, c.next)
	if newFam == "" {
		return nil
	}

	group := c.newGroup
	if group == "" {
		group = c.currentGroup
	}

	fam, known := c.groupFamily(group)
	if !known || fam == newFam {
		return nil
	}

	if c.newGroup != "" {
		return rdsdriver.NewParameterCombinationError("The " + c.kind + " parameter group " + group +
			" has family " + fam + ", which does not match the family " + newFam + " of the new engine version.")
	}

	if strings.HasPrefix(group, defaultGroupPrefix) {
		return nil // a default group switches to the new family's default
	}

	return rdsdriver.NewParameterCombinationError("The current " + c.kind + " parameter group " + group +
		" is custom, and the new engine version requires a different parameter group family; " +
		"please specify a new parameter group of family " + newFam + ".")
}

func (c *upgradeCheck) groupFamily(name string) (string, bool) {
	if name == "" {
		return "", false
	}

	if strings.HasPrefix(name, defaultGroupPrefix) {
		return strings.TrimPrefix(name, defaultGroupPrefix), true
	}

	if c.lookupFamily == nil {
		return "", false
	}

	return c.lookupFamily(name)
}

// upgradedDefaultGroup returns the default parameter group a resource moves to
// when a major upgrade changes the family, or "" when it keeps its group.
func upgradedDefaultGroup(engine, cur, next, group string) string {
	if group != "" && !strings.HasPrefix(group, defaultGroupPrefix) {
		return ""
	}

	if !isMajorVersionUpgrade(engine, cur, next) {
		return ""
	}

	fam := familyForVersion(engine, next)
	if fam == "" {
		return ""
	}

	return defaultGroupPrefix + fam
}

func (m *Mock) instanceGroupFamily(name string) (string, bool) {
	pg, ok := m.paramGroups.Get(name)

	return pg.Family, ok
}

func (m *Mock) clusterGroupFamily(name string) (string, bool) {
	pg, ok := m.clusterParamGroups.Get(name)

	return pg.Family, ok
}
