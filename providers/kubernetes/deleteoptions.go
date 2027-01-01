package kubernetes

import (
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	metav1validation "k8s.io/apimachinery/pkg/apis/meta/v1/validation"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// kindStatus is the kind of an error response body.
const kindStatus = "Status"

// preconditionError is the cause the apiserver puts in a precondition conflict.
type preconditionError string

func (e preconditionError) Error() string { return string(e) }

// validateDeleteOptions answers 422, as the apiserver does, to invalid
// DeleteOptions.
func validateDeleteOptions(opts *metav1.DeleteOptions) error {
	if errs := metav1validation.ValidateDeleteOptions(opts); len(errs) > 0 {
		return invalidOptions("DeleteOptions", errs)
	}

	return nil
}

// preconditionsError answers 409 Conflict, as the apiserver does, when the
// delete names a uid or resourceVersion that obj no longer has.
func preconditionsError(opts *metav1.DeleteOptions, group, kind string, obj metav1.Object) error {
	pre := opts.Preconditions
	if pre == nil {
		return nil
	}

	var cause preconditionError

	switch {
	case pre.UID != nil && *pre.UID != obj.GetUID():
		cause = preconditionError(fmt.Sprintf("the UID in the precondition (%s) does not match the UID in record (%s). "+
			"The object might have been modified", *pre.UID, obj.GetUID()))
	case pre.ResourceVersion != nil && *pre.ResourceVersion != obj.GetResourceVersion():
		cause = preconditionError(fmt.Sprintf("the ResourceVersion in the precondition (%s) does not match the "+
			"ResourceVersion in record (%s). The object might have been modified", *pre.ResourceVersion, obj.GetResourceVersion()))
	default:
		return nil
	}

	return statusError(&apierrors.NewConflict(schema.GroupResource{Group: group, Resource: kind}, obj.GetName(), cause).ErrStatus)
}
