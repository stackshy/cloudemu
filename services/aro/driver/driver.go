// Package driver holds the types of Azure Red Hat OpenShift (ARO)
// implementations: clusters, the inputs that write them and the error for a
// property that cannot change. ARO is an Azure-only service, so it has a single
// provider implementation.
package driver

import (
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// OpenShiftCluster is a stored ARO cluster.
type OpenShiftCluster struct {
	ID                string
	Name              string
	ResourceGroup     string
	Subscription      string
	Location          string
	ProvisioningState string
	Version           string
	ConsoleURL        string
	APIServerURL      string
	// APIServerVisibility is Public or Private, set at creation.
	APIServerVisibility string
	Tags                map[string]string
	CreatedAt           time.Time
}

// ClusterInput is the create/update payload the server handler decodes from ARM.
type ClusterInput struct {
	Subscription  string
	ResourceGroup string
	Name          string
	Location      string
	Version       string
	// APIServerVisibility is Public or Private; empty means Public on create
	// and the stored value on update.
	APIServerVisibility string
	Tags                map[string]string
}

// ClusterUpdate is the PATCH payload: a nil Tags map and an empty string leave
// that field unchanged.
type ClusterUpdate struct {
	Tags                map[string]string
	Version             string
	APIServerVisibility string
}

// PropertyChangeError reports an attempt to change a property that ARM does not
// let a PUT or PATCH change. The ARM handler answers it with 400
// PropertyChangeNotAllowed, the code the ARO RP uses.
type PropertyChangeError struct {
	Property string
}

func (e *PropertyChangeError) Error() string {
	return "Changing property '" + e.Property + "' is not allowed."
}

// Unwrap makes a PropertyChangeError an InvalidArgument for callers that check
// cerrors codes.
func (e *PropertyChangeError) Unwrap() error {
	return cerrors.New(cerrors.InvalidArgument, e.Error())
}
