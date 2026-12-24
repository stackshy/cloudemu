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

// inScope reports whether a resource recorded under owner is visible to filter.
// Resource group names ignore case. An empty side matches everything: it is a
// portable API call, or a resource whose group was never recorded.
func inScope(owner, filter scope.Scope) bool {
	return owner.IsZero() || filter.IsZero() || owner.InResourceGroup(filter.Subscription, filter.ResourceGroup)
}

// nameTaken is the error for a name another resource group already uses. Server
// names are DNS names, so they are unique across Azure.
func nameTaken(host string) error {
	return rdsdriver.AzureErrorf(cerrors.AlreadyExists, rdsdriver.AzureCodeNameAlreadyExists,
		"The name '%s' already exists. Choose a different name.", host)
}

func validServerName(name string) bool {
	ok, _ := regexp.MatchString(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`, name)

	return ok && len(name) <= maxServerNameLength
}

// CheckServerName reports whether a new logical server can take name.
func (m *Mock) CheckServerName(_ context.Context, name string) (*rdsdriver.NameAvailability, error) {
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
