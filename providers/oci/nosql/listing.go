package nosql

import (
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
)

// The sort keys, orders and the state that selects every table of ListTables.
const (
	sortByTimeCreated = "timeCreated"
	sortByName        = "name"
	sortOrderAsc      = "ASC"
	sortOrderDesc     = "DESC"
	stateAll          = "ALL"
)

// checkTableFilter refuses a sort key, order or lifecycle state OCI does not
// have.
func checkTableFilter(f *driver.OCITableFilter) error {
	states := []string{stateAll, "CREATING", "UPDATING", "ACTIVE", "DELETING", "DELETED", "FAILED", "INACTIVE"}

	switch {
	case !slices.Contains([]string{"", sortByTimeCreated, sortByName}, f.SortBy):
		return cerrors.Newf(cerrors.InvalidArgument, "sortBy %s is not timeCreated or name", f.SortBy)
	case !slices.Contains([]string{"", sortOrderAsc, sortOrderDesc}, f.SortOrder):
		return cerrors.Newf(cerrors.InvalidArgument, "sortOrder %s is not ASC or DESC", f.SortOrder)
	case f.LifecycleState != "" && !slices.Contains(states, f.LifecycleState):
		return cerrors.Newf(cerrors.InvalidArgument, "lifecycleState %s is not one of %s", f.LifecycleState, strings.Join(states, ", "))
	}

	return nil
}

// sortTables orders a listing by sortBy, timeCreated by default, then by
// name, descending unless sortOrder is ASC.
func sortTables(items []driver.OCITable, sortBy, sortOrder string) {
	slices.SortStableFunc(items, func(a, b driver.OCITable) int {
		c := 0
		if sortBy != sortByName {
			c = strings.Compare(a.TimeCreated, b.TimeCreated)
		}

		if c == 0 {
			c = strings.Compare(a.Name, b.Name)
		}

		if sortOrder != sortOrderAsc {
			c = -c
		}

		return c
	})
}
