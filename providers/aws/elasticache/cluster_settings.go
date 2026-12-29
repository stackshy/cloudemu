package elasticache

import (
	"context"
	"regexp"
	"slices"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

const (
	// Windows ElastiCache assigns when the caller names none. Real ElastiCache
	// picks a 60 minute window per region; a fixed, non-overlapping pair keeps
	// reads stable.
	defaultMaintenanceWindow = "sun:07:00-sun:08:00"
	defaultSnapshotWindow    = "05:00-06:00"

	minutesPerHour           = 60
	minutesPerDay            = 24 * minutesPerHour
	minutesPerWeek           = 7 * minutesPerDay
	minMaintenanceWindowMins = 60
	windowPartCount          = 3
)

// maintenanceWindowRE is the ddd:hh24:mi-ddd:hh24:mi weekly window format.
var maintenanceWindowRE = regexp.MustCompile(
	`^(mon|tue|wed|thu|fri|sat|sun):([01]\d|2[0-3]):[0-5]\d-(mon|tue|wed|thu|fri|sat|sun):([01]\d|2[0-3]):[0-5]\d$`)

//nolint:gochecknoglobals // read-only lookup table
var weekdays = []string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"}

// SecurityGroupResolver is the slice of the networking mock needed to check
// that the security groups a cluster names exist, as real ElastiCache does.
type SecurityGroupResolver interface {
	DescribeSecurityGroups(ctx context.Context, ids []string) ([]netdriver.SecurityGroupInfo, error)
}

// SetSecurityGroupResolver wires the networking mock in. Without it security
// group ids are accepted unchecked.
func (m *Mock) SetSecurityGroupResolver(r SecurityGroupResolver) {
	m.sgResolver = r
}

// checkSecurityGroups fails with InvalidParameterValue when a named security
// group does not exist. It calls another service, so no lock may be held.
func (m *Mock) checkSecurityGroups(ctx context.Context, ids []string) error {
	if m.sgResolver == nil || len(ids) == 0 {
		return nil
	}

	_, err := m.sgResolver.DescribeSecurityGroups(ctx, ids)
	if cerrors.IsNotFound(err) {
		return cerrors.Newf(cerrors.InvalidArgument, "Invalid security group: %s", cerrors.Message(err))
	}

	return err
}

// validateClusterSettings checks the backup and maintenance settings of a
// cluster create or modify; nil means the setting is not being changed.
func validateClusterSettings(engine string, retention *int, snapshotWindow, maintenanceWindow *string) error {
	if err := validateSnapshotSettings(retention, snapshotWindow); err != nil {
		return err
	}

	backupSet := (retention != nil && *retention != 0) || (snapshotWindow != nil && *snapshotWindow != "")
	if backupSet && engine == engineMemcached {
		return newFault(cerrors.InvalidArgument, cachedriver.FaultInvalidParameterCombination,
			"Snapshot retention and snapshot window are not supported for the memcached engine")
	}

	return validateMaintenanceWindow(maintenanceWindow)
}

func validateMaintenanceWindow(window *string) error {
	if window == nil || *window == "" {
		return nil
	}

	w := strings.ToLower(*window)
	if !maintenanceWindowRE.MatchString(w) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"Invalid PreferredMaintenanceWindow %q: the format is ddd:hh24:mi-ddd:hh24:mi", *window)
	}

	if windowLength(w) < minMaintenanceWindowMins {
		return cerrors.New(cerrors.InvalidArgument, "The minimum maintenance window is a 60 minute period")
	}

	return nil
}

// windowLength is the length in minutes of a validated ddd:hh:mi-ddd:hh:mi
// window, wrapping across the end of the week.
func windowLength(w string) int {
	start, end, _ := strings.Cut(w, "-")

	diff := weekMinute(end) - weekMinute(start)
	if diff <= 0 {
		diff += minutesPerWeek
	}

	return diff
}

func weekMinute(s string) int {
	parts := strings.Split(s, ":")
	if len(parts) != windowPartCount {
		return 0
	}

	h, _ := strconv.Atoi(parts[1])
	mi, _ := strconv.Atoi(parts[2])

	return slices.Index(weekdays, parts[0])*minutesPerDay + h*minutesPerHour + mi
}

// normalizeMaintenanceWindow lowercases the window as ElastiCache stores it,
// or assigns the default when none was given.
func normalizeMaintenanceWindow(w string) string {
	if w == "" {
		return defaultMaintenanceWindow
	}

	return strings.ToLower(w)
}

// clusterSnapshotWindow returns the window reported for a cluster: the one
// requested, else the default for Redis/Valkey. Memcached has no backups.
func clusterSnapshotWindow(engine, window string) string {
	if window != "" || engine == engineMemcached {
		return window
	}

	return defaultSnapshotWindow
}
