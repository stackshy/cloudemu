package iam

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/iam/driver"
)

// GetDenyAssignment finds none: only Azure creates deny assignments
// (Blueprints, Managed Applications), and neither is emulated.
func (*Mock) GetDenyAssignment(_ context.Context, id string) (*driver.DenyAssignmentInfo, error) {
	return nil, cerrors.NewReason(cerrors.NotFound, "DenyAssignmentNotFound", "deny assignment "+id+" not found")
}

// ListDenyAssignments returns an empty list.
func (*Mock) ListDenyAssignments(_ context.Context) ([]driver.DenyAssignmentInfo, error) {
	return []driver.DenyAssignmentInfo{}, nil
}
