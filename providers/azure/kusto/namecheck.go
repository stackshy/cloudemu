package kusto

import (
	"context"
	"regexp"

	"github.com/stackshy/cloudemu/v2/services/kusto/driver"
)

// The naming rules of clusters and databases:
// https://learn.microsoft.com/azure/azure-resource-manager/management/resource-name-rules
var (
	clusterName  = regexp.MustCompile(`^[a-z][a-z0-9]{3,21}$`)
	databaseName = regexp.MustCompile(`^[A-Za-z0-9 ._-]{1,260}$`)
)

const (
	reasonInvalid       = "Invalid"
	reasonAlreadyExists = "AlreadyExists"
)

// CheckClusterName reports whether a new cluster in location can take name.
func (m *Mock) CheckClusterName(_ context.Context, location, name string) (driver.NameCheck, error) {
	if !clusterName.MatchString(name) {
		return driver.NameCheck{Reason: reasonInvalid,
			Message: "A cluster name has 4 to 22 lowercase letters and numbers and starts with a letter."}, nil
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.nameTaken(name, location) {
		return driver.NameCheck{Reason: reasonAlreadyExists,
			Message: "Cluster name '" + name + "' is already in use in location '" + location + "'."}, nil
	}

	return driver.NameCheck{Available: true}, nil
}

// CheckDatabaseName reports whether a new database of the cluster can take name.
func (m *Mock) CheckDatabaseName(_ context.Context, ref driver.ClusterRef, name string) (driver.NameCheck, error) {
	d, err := m.cluster(ref)
	if err != nil {
		return driver.NameCheck{}, err
	}

	if !databaseName.MatchString(name) {
		return driver.NameCheck{Reason: reasonInvalid,
			Message: "A database name has 1 to 260 letters, numbers, underscores, hyphens, spaces and periods."}, nil
	}

	if _, taken := d.Databases[databaseKey(name)]; taken {
		return driver.NameCheck{Reason: reasonAlreadyExists, Message: "Database name '" + name + "' is already in use."}, nil
	}

	return driver.NameCheck{Available: true}, nil
}
