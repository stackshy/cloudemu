package armdeployments

import (
	"cmp"
	"context"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/armdeployments/driver"
	subdriver "github.com/stackshy/cloudemu/v2/services/subscriptions/driver"
)

const (
	modeIncremental    = "Incremental"
	provisioningCreate = "Create"
)

// DeploymentMode returns the mode in Azure's casing. A client may send it in
// any case.
//
//cloudemu:nointercept a check inside a deployment, which is intercepted itself
func (*Mock) DeploymentMode(resourceGroup, mode string) (string, error) {
	switch {
	case strings.EqualFold(mode, modeIncremental):
		return modeIncremental, nil
	case strings.EqualFold(mode, modeComplete) && resourceGroup == "":
		return "", cerrors.NewReason(cerrors.InvalidArgument, driver.ReasonInvalidContent,
			"The deployment mode 'Complete' is not supported for subscription level deployments. "+
				"Only resource group deployments support the 'Complete' mode.")
	case strings.EqualFold(mode, modeComplete):
		return modeComplete, nil
	case mode == "":
		return "", cerrors.NewReason(cerrors.InvalidArgument, driver.ReasonInvalidContent,
			"The request content was invalid and could not be deserialized: 'Required property 'mode' not found in JSON.'.")
	}

	return "", cerrors.NewReason(cerrors.InvalidArgument, driver.ReasonInvalidContent,
		"The deployment mode '"+mode+"' is not valid. The supported modes are 'Incremental' and 'Complete'.")
}

// DeploymentLocation returns the region a subscription deployment is stored in.
//
//cloudemu:nointercept a check inside a deployment, which is intercepted itself
func (m *Mock) DeploymentLocation(subscription, name, location string) (string, error) {
	loc := strings.TrimSpace(location)
	if loc == "" {
		return "", cerrors.NewReason(cerrors.InvalidArgument, driver.ReasonInvalidContent,
			"The deployment location must be specified for subscription level deployments. "+
				"The request content was invalid: 'Required property 'location' not found in JSON.'.")
	}

	if !subdriver.IsRegion(loc) {
		return "", cerrors.NewReason(cerrors.InvalidArgument, driver.ReasonLocationNotAvailable,
			"The provided location '"+loc+"' is not available for resource group. "+
				"List of available regions can be found at the locations API.")
	}

	canonical := subdriver.CanonicalLocation(loc)

	if prev, ok := m.Recorded(subscription, "", name); ok && prev.Location != "" &&
		subdriver.NormalizeLocation(prev.Location) != subdriver.NormalizeLocation(canonical) {
		return "", cerrors.NewReason(cerrors.InvalidArgument, driver.ReasonInvalidLocation,
			"Invalid deployment location '"+canonical+"'. The deployment '"+name+
				"' already exists in location '"+prev.Location+"'.")
	}

	return canonical, nil
}

// CancelDeployment refuses to cancel: a deployment runs inside its PUT, so a
// stored one has always finished.
func (m *Mock) CancelDeployment(_ context.Context, sub, rg, name string) error {
	d, err := m.deployment(sub, rg, name)
	if err != nil {
		return err
	}

	return cerrors.NewReason(cerrors.FailedPrecondition, driver.ReasonCannotBeCancelled,
		"The deployment '"+name+"' cannot be canceled because it is in the terminal state '"+d.ProvisioningState+"'.")
}

// GetDeploymentOperation returns an operation and the deployment it is of.
func (m *Mock) GetDeploymentOperation(_ context.Context, sub, rg, name, id string) (*driver.Deployment, *driver.Operation, error) {
	d, err := m.deployment(sub, rg, name)
	if err != nil {
		return nil, nil, err
	}

	for i := range d.Operations {
		if strings.EqualFold(d.Operations[i].OperationID, id) {
			return d, &d.Operations[i], nil
		}
	}

	return nil, nil, cerrors.NewReason(cerrors.NotFound, driver.ReasonOperationNotFound,
		"The deployment operation '"+id+"' could not be found.")
}

func (m *Mock) deployment(sub, rg, name string) (*driver.Deployment, error) {
	d, ok := m.Recorded(sub, rg, name)
	if !ok {
		return nil, cerrors.NewReasonf(cerrors.NotFound, driver.ReasonNotFound, "Deployment '%s' could not be found.", name)
	}

	return d, nil
}

// view returns a copy of a stored deployment, with the default of what its
// operations did.
func view(stored *driver.Deployment) driver.Deployment {
	d := stored.Clone()

	for i := range d.Operations {
		op := &d.Operations[i]
		op.ProvisioningOperation = cmp.Or(op.ProvisioningOperation, provisioningCreate)
	}

	return d
}

// DeploymentName refuses a deployment name Azure refuses: 1 to 64
// alphanumerics, underscores, parentheses, hyphens and periods.
//
//cloudemu:nointercept a check inside a deployment, which is intercepted itself
func (*Mock) DeploymentName(name string) error {
	valid := len(name) >= 1 && len(name) <= 64
	for _, c := range name {
		ok := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' ||
			c == '_' || c == '(' || c == ')' || c == '-' || c == '.'
		valid = valid && ok
	}

	if !valid {
		return cerrors.NewReason(cerrors.InvalidArgument, driver.ReasonInvalidContent,
			"The deployment name '"+name+"' is not valid: 1 to 64 alphanumerics, underscores, parentheses, hyphens and periods.")
	}

	return nil
}
