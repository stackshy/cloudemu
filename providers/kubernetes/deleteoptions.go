package kubernetes

import (
	"context"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	metav1validation "k8s.io/apimachinery/pkg/apis/meta/v1/validation"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// kindStatus is the kind of an error response body.
const kindStatus = "Status"

type deleteOptionsKey struct{}

// deleteOptionsValue is what WithDeleteOptions stores: the options, or the
// error parsing them gave.
type deleteOptionsValue struct {
	opts metav1.DeleteOptions
	err  error
}

// preconditionError is the cause the apiserver puts in a precondition conflict.
type preconditionError string

func (e preconditionError) Error() string { return string(e) }

// WithDeleteOptions returns ctx carrying the DeleteOptions of a delete,
// deletecollection or eviction, or the error parsing them gave. The cluster's
// HTTP paths read them from the request context and answer the error where
// the apiserver checks its options.
func WithDeleteOptions(ctx context.Context, opts *metav1.DeleteOptions, err error) context.Context {
	return context.WithValue(ctx, deleteOptionsKey{}, deleteOptionsValue{opts: *opts, err: err})
}

// deleteOptionsOf returns what WithDeleteOptions stored on ctx.
func deleteOptionsOf(ctx context.Context) (metav1.DeleteOptions, error) {
	v, _ := ctx.Value(deleteOptionsKey{}).(deleteOptionsValue)

	return v.opts, v.err
}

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
