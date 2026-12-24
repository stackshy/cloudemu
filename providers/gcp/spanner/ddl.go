package spanner

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	spdriver "github.com/stackshy/cloudemu/v2/services/spanner/driver"
)

// The emulator does not run DDL. It stores the statements and reads only the ones
// that change what the admin API reports: database options and roles.
var (
	alterDatabasePattern = regexp.MustCompile(`(?is)^\s*ALTER\s+DATABASE\s+\S+\s+SET\s+(.*?)\s*;?\s*$`)
	// GoogleSQL writes OPTIONS (name = value, ...); PostgreSQL writes spanner.name TO value.
	optionPattern = regexp.MustCompile(`(?i)(?:spanner\.)?(version_retention_period|default_leader)\s*(?:=|\bTO\b)\s*('[^']*'|"[^"]*"|\w+)`)
	rolePattern   = regexp.MustCompile("(?i)^\\s*(CREATE|DROP)\\s+ROLE\\s+[`\"]?([A-Za-z]\\w*)")
)

const (
	minRetention = time.Hour
	maxRetention = 7 * 24 * time.Hour
)

// applyDDL appends statements to db and applies their database options. db is
// left partly changed on error, so callers pass a copy they can discard.
func applyDDL(db *spdriver.Database, statements []string) error {
	for _, stmt := range statements {
		if strings.TrimSpace(stmt) == "" {
			return cerrors.New(cerrors.InvalidArgument, "DDL statements must not be empty")
		}

		if err := applyDatabaseOptions(db, stmt); err != nil {
			return err
		}
	}

	db.DDL = append(db.DDL, statements...)

	return nil
}

func applyDatabaseOptions(db *spdriver.Database, stmt string) error {
	alter := alterDatabasePattern.FindStringSubmatch(stmt)
	if alter == nil {
		return nil
	}

	for _, m := range optionPattern.FindAllStringSubmatch(alter[1], -1) {
		value := strings.Trim(m[2], `'"`)
		if strings.EqualFold(value, "null") || strings.EqualFold(value, "default") {
			value = ""
		}

		if strings.EqualFold(m[1], "default_leader") {
			db.DefaultLeader = value
			continue
		}

		if value == "" {
			value = spdriver.DefaultVersionRetentionPeriod
		}

		if _, err := parseRetention(value); err != nil {
			return err
		}

		db.VersionRetentionPeriod = value
	}

	return nil
}

// parseRetention parses a version_retention_period such as "3600s", "90m", "36h"
// or "7d", which must lie between one hour and seven days.
func parseRetention(value string) (time.Duration, error) {
	invalid := cerrors.Newf(cerrors.InvalidArgument,
		"invalid version_retention_period %q: it must be between 1h and 7d", value)

	if len(value) < 2 { //nolint:mnd // a number and a unit
		return 0, invalid
	}

	units := map[byte]time.Duration{'s': time.Second, 'm': time.Minute, 'h': time.Hour, 'd': 24 * time.Hour}
	unit, ok := units[value[len(value)-1]]
	n, err := strconv.ParseInt(value[:len(value)-1], 10, 64)

	// The count is bounded before multiplying so a huge number cannot overflow.
	if !ok || err != nil || n <= 0 || n > int64(maxRetention/unit) {
		return 0, invalid
	}

	if d := time.Duration(n) * unit; d >= minRetention {
		return d, nil
	}

	return 0, invalid
}

// rolesFromDDL replays CREATE ROLE and DROP ROLE over the system roles.
func rolesFromDDL(ddl []string) []string {
	roles := []string{"public", "spanner_info_reader", "spanner_sys_reader"}

	for _, stmt := range ddl {
		m := rolePattern.FindStringSubmatch(stmt)
		if m == nil {
			continue
		}

		roles = slices.DeleteFunc(roles, func(r string) bool { return r == m[2] })
		if strings.EqualFold(m[1], "create") {
			roles = append(roles, m[2])
		}
	}

	slices.Sort(roles)

	return roles
}
