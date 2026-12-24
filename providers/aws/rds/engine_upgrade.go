package rds

import (
	"cmp"
	"slices"
	"strconv"
	"strings"

	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

const (
	enginePostgres       = "postgres"
	engineAuroraPostgres = "aurora-postgresql"
	engineAuroraMySQL    = "aurora-mysql"
	engineMariaDB        = "mariadb"
	defaultGroupPrefix   = "default."
	pgSingleMajorFrom    = 10
	// neptuneMinorFamilyFrom is the Neptune 1.x minor from which the family
	// carries major.minor (neptune1.2); earlier releases share neptune1.
	neptuneMinorFamilyFrom = 2

	// Prefixes shared by every edition of the engine (oracle-ee, oracle-se2).
	engineOraclePrefix    = "oracle-"
	engineSQLServerPrefix = "sqlserver-"
	engineDB2Prefix       = "db2-"

	groupTargetInstance = "instance"
	groupTargetCluster  = "cluster"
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
	case strings.HasPrefix(engine, engineSQLServerPrefix) || strings.HasPrefix(engine, engineOraclePrefix):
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
// ("" for engines without a modeled family), named as RDS reports it in
// DescribeDBEngineVersions.DBParameterGroupFamily: postgres15, mysql8.0,
// aurora-mysql8.0, oracle-ee-19, sqlserver-ee-15.0, db2-se-11.5, neptune1.
func familyForVersion(engine, version string) string {
	if fam, ok := editionFamily(engine, version); ok {
		return fam
	}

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

// editionFamily names the families whose spelling differs from <engine><major>:
// oracle-* is <engine>-<major> (oracle-ee-19), sqlserver-* and db2-* are
// <engine>-<major>.<minor> (sqlserver-ee-15.0, db2-ae-11.5), and Neptune
// releases before 1.2 share the neptune1 family. ok is false for every other
// engine. RDS Custom engines (custom-*) take no parameter group, so they never
// match.
//
// The ("", true) returns are intentional. When an oracle-* version has no
// number, or a sqlserver-*/db2-* version has no major.minor pair (e.g. "" or
// "15"), the family cannot be named, so familyForVersion returns "" rather than
// guessing a <engine><major> spelling. Its callers then skip the family check
// (checkGroupFamily) and assign no default group (defaultParameterGroupName).
func editionFamily(engine, version string) (string, bool) {
	nums := versionNumbers(version)

	switch {
	case strings.HasPrefix(engine, engineOraclePrefix):
		if len(nums) == 0 {
			return "", true
		}

		return engine + "-" + strconv.Itoa(nums[0]), true
	case strings.HasPrefix(engine, engineSQLServerPrefix) || strings.HasPrefix(engine, engineDB2Prefix):
		if len(nums) < 2 { //nolint:mnd // major.minor
			return "", true
		}

		return engine + "-" + joinInts(nums[:2]), true
	case engine == engineNeptune && len(nums) >= 2 && nums[0] == 1 && nums[1] < neptuneMinorFamilyFrom:
		return engineNeptune + "1", true
	default:
		return "", false
	}
}

// familyMajors lists, per engine, the major versions RDS has released, spelled
// as in the parameter-group family name. engineVersionCatalog lists only a
// representative subset of versions (and no Oracle, SQL Server or Db2), while
// creates accept any version, so the known families need their own list. The
// Oracle, SQL Server and Db2 entries apply to every edition of the engine.
//
//nolint:gochecknoglobals // static lookup table
var familyMajors = map[string][]string{
	enginePostgres: {
		"9.3", "9.4", "9.5", "9.6", "10", "11", "12", "13", "14", "15", "16", "17", "18",
	},
	engineAuroraPostgres: {"9.6", "10", "11", "12", "13", "14", "15", "16", "17", "18"},
	baseMySQL:            {"5.5", "5.6", "5.7", "8.0", "8.4", "9.7"},
	engineAuroraMySQL:    {"5.7", "8.0", "8.4"},
	engineMariaDB: {
		"10.0", "10.1", "10.2", "10.3", "10.4", "10.5", "10.6", "10.11", "11.4", "11.8", "12.3",
	},
	engineDocDB:           {"3.6", "4.0", "5.0", "8.0"},
	engineNeptune:         {"1", "1.2", "1.3", "1.4"},
	engineOraclePrefix:    {"11", "12", "18", "19", "21", "26"},
	engineSQLServerPrefix: {"10.50", "11.0", "12.0", "13.0", "14.0", "15.0", "16.0", "17.0"},
	engineDB2Prefix:       {"11.5", "12.1"},
}

// isKnownFamily reports whether family is a parameter-group family of a
// released major version of some engine (postgres15, mysql8.0, oracle-ee-19,
// sqlserver-ee-15.0, neptune1). It rejects names such as "bogus",
// "postgres16.2" or "postgres99", so only real "default.<family>" groups
// resolve.
func isKnownFamily(family string) bool {
	for engine := range validEngines {
		prefix, majors := engine, familyMajors[engine]

		for _, edition := range []string{engineOraclePrefix, engineSQLServerPrefix, engineDB2Prefix} {
			if strings.HasPrefix(engine, edition) {
				prefix, majors = engine+"-", familyMajors[edition]
			}
		}

		if major, ok := strings.CutPrefix(family, prefix); ok && slices.Contains(majors, major) {
			return true
		}
	}

	return false
}

// groupFamilyOf resolves a parameter group's family: the suffix of a
// "default.<family>" name, else lookup for a stored custom group.
func groupFamilyOf(name string, lookup func(string) (string, bool)) (string, bool) {
	if name == "" {
		return "", false
	}

	if fam, ok := defaultGroupFamily(name); ok {
		return fam, true
	}

	if lookup == nil {
		return "", false
	}

	return lookup(name)
}

// checkGroupFamily rejects a parameter group named on a create or modify
// request whose family is not the family of the resource's engine version, as
// RDS does with InvalidParameterCombination. A "default.<family>" name of no
// known family names no group and is NotFound. Other groups of unknown family
// and engines with no modeled family are not checked. The caller holds m.mu.
func checkGroupFamily(group, engine, version, target string, lookup func(string) (string, bool)) error {
	want := familyForVersion(engine, version)
	if group == "" || want == "" || group == defaultGroupPrefix+want {
		return nil
	}

	fam, ok := groupFamilyOf(group, lookup)
	if !ok {
		return missingDefaultGroupErr(group, target)
	}

	if fam == want {
		return nil
	}

	return rdsdriver.NewParameterCombinationError("The parameter group " + group + " with DBParameterGroupFamily " +
		fam + " can't be used for this " + target + ". Use a parameter group with DBParameterGroupFamily " + want + ".")
}

// missingDefaultGroupErr is the NotFound error for a "default." group name that
// did not resolve, and nil for any other name.
func missingDefaultGroupErr(group, target string) error {
	if !strings.HasPrefix(group, defaultGroupPrefix) {
		return nil
	}

	if target == groupTargetCluster {
		return errClusterParameterGroupNotFound(group)
	}

	return errParameterGroupNotFound(group)
}

// checkModifyInstanceGroup checks the family of a parameter group named on
// ModifyDBInstance against the engine version the instance has once the request
// is applied. ApplyImmediately also applies a pending upgrade. The caller holds
// m.mu.
func (m *Mock) checkModifyInstanceGroup(inst *rdsdriver.Instance, input *rdsdriver.ModifyInstanceInput) error {
	pending := ""
	if input.ApplyImmediately && inst.PendingModifiedValues != nil {
		pending = inst.PendingModifiedValues.EngineVersion
	}

	return checkGroupFamily(input.DBParameterGroupName, inst.Engine,
		cmp.Or(input.EngineVersion, pending, inst.EngineVersion), groupTargetInstance, m.instanceGroupFamily)
}

// checkModifyClusterGroup is checkModifyInstanceGroup for ModifyDBCluster.
func (m *Mock) checkModifyClusterGroup(cluster *rdsdriver.Cluster, input *rdsdriver.ModifyInstanceInput) error {
	pending := ""
	if input.ApplyImmediately && cluster.PendingModifiedValues != nil {
		pending = cluster.PendingModifiedValues.EngineVersion
	}

	return checkGroupFamily(input.DBClusterParameterGroupName, cluster.Engine,
		cmp.Or(input.EngineVersion, pending, cluster.EngineVersion), groupTargetCluster, m.clusterGroupFamily)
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
	return groupFamilyOf(name, c.lookupFamily)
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
