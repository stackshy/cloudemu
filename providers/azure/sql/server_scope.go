package sql

import (
	"context"
	"regexp"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	serverDomain          = ".database.windows.net"
	managedInstanceDomain = ".managed.database.windows.net"

	maxServerNameLength = 63

	invalidNameMessage = "Specified server name contains unsupported characters or is too long. " +
		"Server name must be no longer than 63 characters long, contain only lower-case characters or digits, " +
		"cannot contain '.' or '_' characters and can't start or end with '-' character."
)

var (
	_ rdsdriver.ScopedClusters         = (*Mock)(nil)
	_ rdsdriver.ScopedManagedInstances = (*Mock)(nil)
	_ rdsdriver.ServerNameChecker      = (*Mock)(nil)
)

// nameTaken is the error for a name another resource group already uses. Server
// names are DNS names, so they are unique across Azure.
func nameTaken(host string) error {
	return cerrors.NewReason(cerrors.FailedPrecondition, rdsdriver.ReasonNameAlreadyExists,
		"The name '"+host+"' already exists. Choose a different name.")
}

func validServerName(name string) bool {
	ok, _ := regexp.MatchString(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`, name)

	return ok && len(name) <= maxServerNameLength
}

// CheckServerName reports whether a new logical server can take name.
func (m *Mock) CheckServerName(
	_ context.Context, name, resourceType string,
) (*rdsdriver.NameAvailability, error) {
	if !strings.EqualFold(resourceType, armProvider+"/servers") {
		return nil, cerrors.NewReason(cerrors.InvalidArgument, rdsdriver.ReasonUnknownNameType,
			"An unknown name type was encountered during a name availability check.")
	}

	if !validServerName(name) {
		return &rdsdriver.NameAvailability{Name: name, Reason: "Invalid", Message: invalidNameMessage}, nil
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	for _, id := range m.clusters.Keys() {
		if strings.EqualFold(id, name) {
			return &rdsdriver.NameAvailability{Name: name, Reason: "AlreadyExists",
				Message: "Specified server name is already used"}, nil
		}
	}

	return &rdsdriver.NameAvailability{Name: name, Available: true}, nil
}

// GetClusterInScope returns a server of filter.
//
//cloudemu:name DescribeClusters
func (m *Mock) GetClusterInScope(_ context.Context, id string, filter scope.Scope) (*rdsdriver.Cluster, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	cluster, ok := m.clusters.Get(id)
	if !ok || !cluster.Scope.VisibleIn(filter) {
		return nil, cerrors.Newf(cerrors.NotFound, "Azure SQL server %q not found", id)
	}

	out := cloneCluster(cluster)

	return &out, nil
}

// GetManagedInstanceInScope returns a managed instance of filter.
//
//cloudemu:name GetManagedInstance
func (m *Mock) GetManagedInstanceInScope(
	ctx context.Context, name string, filter scope.Scope,
) (*rdsdriver.ManagedInstance, error) {
	out, err := m.GetManagedInstance(ctx, name)
	if err != nil {
		return nil, err
	}

	if !out.Scope.VisibleIn(filter) {
		return nil, cerrors.Newf(cerrors.NotFound, "managed instance %q not found", name)
	}

	return out, nil
}
